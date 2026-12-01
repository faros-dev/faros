package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/store"
)

// Bounds on a digest's settings.
const (
	digestMinInterval   = time.Hour
	digestMaxInterval   = 7 * 24 * time.Hour
	digestMaxTimes      = 6
	digestDefaultStale  = 4 * 24 * time.Hour
	digestMinStale      = time.Hour
	digestMaxStale      = 90 * 24 * time.Hour
	digestDefaultRemind = 24 * time.Hour
	digestMinRemind     = time.Hour
	digestMaxRemind     = 30 * 24 * time.Hour
	digestMaxSecret     = 500
	digestMaxItems      = 500
	digestMaxDeliveries = 100
)

var (
	digestNameRE  = regexp.MustCompile(`^[^\s][^\n]{0,98}[^\s]$|^[^\s]$`)
	githubLoginRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	repoNameRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	timeOfDayRE   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

type digestService struct {
	reagentv1.UnimplementedDigestServiceServer
	s *Server
}

var digestFormatPB = map[string]reagentv1.DigestFormat{
	store.FormatJSON:    reagentv1.DigestFormat_DIGEST_FORMAT_JSON,
	store.FormatSlack:   reagentv1.DigestFormat_DIGEST_FORMAT_SLACK,
	store.FormatDiscord: reagentv1.DigestFormat_DIGEST_FORMAT_DISCORD,
}

// formatForWebhook refuses a format the webhook's host is known not to
// take, so the mismatch shows when the digest is saved and not as a 400 on
// every delivery. An unknown host takes any format.
func formatForWebhook(webhookURL, format string) error {
	if webhookURL == "" {
		return nil
	}
	u, err := url.Parse(webhookURL)
	if err != nil {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	discord := host == "discord.com" || host == "discordapp.com" || strings.HasSuffix(host, ".discord.com") || strings.HasSuffix(host, ".discordapp.com")
	// Discord also offers a Slack-compatible endpoint, the webhook URL with
	// "/slack" appended, which takes the Slack shape.
	slackCompatible := strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/slack")
	switch {
	case host == "hooks.slack.com" && format != store.FormatSlack:
		return invalid("a Slack incoming webhook takes the Slack format; pick it under Format")
	case discord && slackCompatible && format != store.FormatSlack:
		return invalid("a Discord webhook URL ending in /slack takes the Slack format; pick it under Format, or drop the /slack and pick Discord")
	case discord && !slackCompatible && format != store.FormatDiscord:
		return invalid("a Discord webhook takes the Discord format; pick it under Format")
	}
	return nil
}

// digestPB renders a digest. Without full, the webhook URL is cut to its
// scheme and host: an incoming-webhook URL lets whoever has it post to the
// channel, so only those who may edit the digest read it back whole.
func digestPB(d *store.Digest, full bool) *reagentv1.Digest {
	webhook := d.WebhookURL
	if !full {
		webhook = webhookOrigin(webhook)
	}
	spec := &reagentv1.DigestSpec{
		Name: d.Name, ConnectionId: d.ConnectionID, Login: d.Login, Prompt: d.Prompt,
		Schedule: &reagentv1.DigestSchedule{
			IntervalSeconds: d.IntervalSeconds, Times: d.Times, Weekdays: d.Weekdays, TimeZone: d.TimeZone,
		},
		StaleAfterSeconds: d.StaleAfterSeconds, RemindEverySeconds: d.RemindEverySeconds,
		WebhookUrl: webhook, Format: digestFormatPB[d.Format], Enabled: d.Enabled,
	}
	for _, r := range d.Repositories {
		spec.Repositories = append(spec.Repositories, &reagentv1.DigestRepository{
			FullName: r.FullName, AllPullRequests: r.PullRequests, AllIssues: r.Issues, UnreviewedPullRequests: r.Unreviewed,
		})
	}
	return &reagentv1.Digest{
		Id: d.ID, Spec: spec, ConnectionName: d.ConnectionName, ConnectionLogin: d.ConnectionLogin,
		HasWebhookSecret: len(d.EncWebhookSecret) > 0, CursorAt: ts(d.CursorAt), NextDueAt: tsPtr(d.NextDueAt),
		LastRunId: deref(d.LastRunID), LastSentAt: tsPtr(d.LastSentAt), LastError: d.LastError,
		LookedAt: tsPtr(d.LookedAt), LastOutcome: d.LastOutcome,
		CreatedAt: ts(d.CreatedAt), UpdatedAt: ts(d.UpdatedAt),
	}
}

// webhookOrigin is a URL's scheme and host, without the path that may be a
// credential; empty for an empty URL.
func webhookOrigin(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(hidden)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

func digestItemPB(i store.DigestItem) *reagentv1.DigestItem {
	return &reagentv1.DigestItem{
		Key: i.Key, Kind: i.Kind, Repository: i.Repository, Number: i.Number, Title: i.Title, Url: i.URL,
		FirstSeenAt: ts(i.FirstSeenAt), LastSentAt: tsPtr(i.LastSentAt), Text: i.Text,
	}
}

func digestDeliveryPB(d store.DigestDelivery) *reagentv1.DigestDelivery {
	return &reagentv1.DigestDelivery{
		Id: d.ID, RunId: deref(d.RunID), Attempt: d.Attempt, StatusCode: d.StatusCode, Response: d.Response,
		Error: d.Error, SentAt: ts(d.SentAt),
	}
}

func invalid(format string, args ...any) error {
	return status.Errorf(codes.InvalidArgument, format, args...)
}

// digestFromSpec validates what a person set and returns the digest to store,
// without its ID. replaceSecret says a webhook secret was given.
func (x *digestService) digestFromSpec(ctx context.Context, org *store.Org, spec *reagentv1.DigestSpec) (d *store.Digest, replaceSecret bool, err error) {
	if spec == nil {
		return nil, false, invalid("spec is required")
	}
	d = &store.Digest{OrgID: org.ID, Name: strings.TrimSpace(spec.GetName())}
	if !digestNameRE.MatchString(d.Name) {
		return nil, false, invalid("name must be 1-100 characters on one line")
	}
	conn, err := x.s.store.ConnectionForOrg(ctx, org.ID, spec.GetConnectionId())
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, invalid("the connection does not exist in this organization")
	}
	if err != nil {
		return nil, false, err
	}
	if conn.Kind != store.KindGitHubUser {
		return nil, false, invalid("a digest reads GitHub as a GitHub user: pick a connection made from a personal access token")
	}
	d.ConnectionID = conn.ID
	d.Login = strings.TrimPrefix(strings.TrimSpace(spec.GetLogin()), "@")
	if d.Login == "" {
		d.Login = conn.Slug
	}
	if !githubLoginRE.MatchString(d.Login) {
		return nil, false, invalid("login %q is not a GitHub login", d.Login)
	}
	if len(spec.GetRepositories()) == 0 {
		return nil, false, invalid("name at least one repository")
	}
	if len(spec.GetRepositories()) > digestMaxRepositories {
		return nil, false, invalid("at most %d repositories", digestMaxRepositories)
	}
	seen := map[string]bool{}
	for _, r := range spec.GetRepositories() {
		full := strings.TrimSpace(r.GetFullName())
		if !repoNameRE.MatchString(full) {
			return nil, false, invalid("repository %q is not owner/name", full)
		}
		if seen[strings.ToLower(full)] {
			return nil, false, invalid("repository %s is listed twice", full)
		}
		seen[strings.ToLower(full)] = true
		d.Repositories = append(d.Repositories, store.DigestRepository{
			FullName: full, PullRequests: r.GetAllPullRequests(), Issues: r.GetAllIssues(), Unreviewed: r.GetUnreviewedPullRequests(),
		})
	}
	d.Prompt = strings.TrimSpace(spec.GetPrompt())
	if len(d.Prompt) > maxDigestPrompt {
		return nil, false, invalid("the prompt must be at most %d characters", maxDigestPrompt)
	}
	if err := digestSchedule(d, spec.GetSchedule()); err != nil {
		return nil, false, err
	}
	if d.StaleAfterSeconds, err = seconds(spec.GetStaleAfterSeconds(), digestDefaultStale, digestMinStale, digestMaxStale, "stale_after_seconds"); err != nil {
		return nil, false, err
	}
	if d.RemindEverySeconds, err = seconds(spec.GetRemindEverySeconds(), digestDefaultRemind, digestMinRemind, digestMaxRemind, "remind_every_seconds"); err != nil {
		return nil, false, err
	}
	if raw := strings.TrimSpace(spec.GetWebhookUrl()); raw != "" {
		if d.WebhookURL, err = validateWebhookURL(raw, x.s.cfg.WebhookAllowPrivate); err != nil {
			return nil, false, invalid("%s", err.Error())
		}
	}
	switch spec.GetFormat() {
	case reagentv1.DigestFormat_DIGEST_FORMAT_UNSPECIFIED, reagentv1.DigestFormat_DIGEST_FORMAT_JSON:
		d.Format = store.FormatJSON
	case reagentv1.DigestFormat_DIGEST_FORMAT_SLACK:
		d.Format = store.FormatSlack
	case reagentv1.DigestFormat_DIGEST_FORMAT_DISCORD:
		d.Format = store.FormatDiscord
	default:
		return nil, false, invalid("unknown format")
	}
	if err := formatForWebhook(d.WebhookURL, d.Format); err != nil {
		return nil, false, err
	}
	d.Enabled = spec.GetEnabled()
	if secret := spec.GetWebhookSecret(); secret != "" {
		if len(secret) > digestMaxSecret {
			return nil, false, invalid("the webhook secret must be at most %d characters", digestMaxSecret)
		}
		if x.s.box == nil {
			return nil, false, status.Error(codes.FailedPrecondition, "the server has no encryption key, so a webhook secret cannot be stored")
		}
		replaceSecret = true
	}
	return d, replaceSecret, nil
}

// digestSchedule validates a schedule onto d.
func digestSchedule(d *store.Digest, sched *reagentv1.DigestSchedule) error {
	d.TimeZone = strings.TrimSpace(sched.GetTimeZone())
	if d.TimeZone == "" {
		d.TimeZone = "UTC"
	}
	if _, err := time.LoadLocation(d.TimeZone); err != nil {
		return invalid("time zone %q is unknown; use an IANA name such as Europe/Vilnius", d.TimeZone)
	}
	if n := sched.GetIntervalSeconds(); n != 0 {
		if n < int32(digestMinInterval.Seconds()) || n > int32(digestMaxInterval.Seconds()) {
			return invalid("interval_seconds must be between an hour and seven days")
		}
		d.IntervalSeconds = n
		d.Times, d.Weekdays = []string{}, []int32{}
		return nil
	}
	if len(sched.GetTimes()) == 0 {
		return invalid("the schedule needs an interval or at least one time of day")
	}
	if len(sched.GetTimes()) > digestMaxTimes {
		return invalid("at most %d times of day", digestMaxTimes)
	}
	for _, t := range sched.GetTimes() {
		t = strings.TrimSpace(t)
		if !timeOfDayRE.MatchString(t) {
			return invalid("time %q is not HH:MM", t)
		}
		d.Times = append(d.Times, t)
	}
	days := sched.GetWeekdays()
	if len(days) == 0 {
		days = []int32{1, 2, 3, 4, 5}
	}
	seen := map[int32]bool{}
	for _, w := range days {
		if w < 0 || w > 6 {
			return invalid("weekday %d is not between 0 (Sunday) and 6 (Saturday)", w)
		}
		if !seen[w] {
			seen[w] = true
			d.Weekdays = append(d.Weekdays, w)
		}
	}
	return nil
}

// seconds validates a duration setting given in seconds; 0 means the default.
func seconds(given int32, def, min, max time.Duration, field string) (int32, error) {
	if given == 0 {
		return int32(def.Seconds()), nil
	}
	if given < int32(min.Seconds()) || given > int32(max.Seconds()) {
		return 0, invalid("%s must be between %s and %s", field, min, max)
	}
	return given, nil
}

func (x *digestService) ListDigests(ctx context.Context, req *reagentv1.ListDigestsRequest) (*reagentv1.ListDigestsResponse, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	digests, err := x.s.store.ListDigests(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &reagentv1.ListDigestsResponse{}
	for _, d := range digests {
		resp.Digests = append(resp.Digests, digestPB(d, org.Role.AtLeast(store.RoleAdmin)))
	}
	return resp, nil
}

func (x *digestService) GetDigest(ctx context.Context, req *reagentv1.GetDigestRequest) (*reagentv1.Digest, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	d, err := x.s.store.GetDigest(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	return digestPB(d, org.Role.AtLeast(store.RoleAdmin)), nil
}

func (x *digestService) CreateDigest(ctx context.Context, req *reagentv1.CreateDigestRequest) (*reagentv1.Digest, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	d, hasSecret, err := x.digestFromSpec(ctx, org, req.GetSpec())
	if err != nil {
		return nil, err
	}
	if hasSecret {
		// Sealed under an ID of its own, which the row then takes.
		id, err := x.s.store.NewID(ctx)
		if err != nil {
			return nil, err
		}
		d.EncWebhookSecret = x.s.box.Seal([]byte(req.GetSpec().GetWebhookSecret()), digestSecretLabel(id))
		d.ID = id
	}
	now := time.Now()
	next := nextDigestDue(d, now)
	d.NextDueAt = &next
	if u := currentUser(ctx); u != nil {
		d.CreatedBy = &u.ID
	}
	created, err := x.s.store.InsertDigest(ctx, d)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a digest named %q already exists in %s", d.Name, org.Slug)
	}
	if err != nil {
		return nil, err
	}
	return digestPB(created, true), nil
}

func (x *digestService) UpdateDigest(ctx context.Context, req *reagentv1.UpdateDigestRequest) (*reagentv1.Digest, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	old, err := x.s.store.GetDigest(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	d, replaceSecret, err := x.digestFromSpec(ctx, org, req.GetSpec())
	if err != nil {
		return nil, err
	}
	d.ID = old.ID
	if replaceSecret {
		d.EncWebhookSecret = x.s.box.Seal([]byte(req.GetSpec().GetWebhookSecret()), digestSecretLabel(d.ID))
	}
	// A new schedule starts from now; the same one keeps its next time.
	next := nextDigestDue(d, time.Now())
	if sameSchedule(old, d) && old.NextDueAt != nil {
		next = *old.NextDueAt
	}
	d.NextDueAt = &next
	updated, err := x.s.store.UpdateDigest(ctx, d, replaceSecret)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a digest named %q already exists in %s", d.Name, org.Slug)
	}
	if err != nil {
		return nil, err
	}
	return digestPB(updated, true), nil
}

func sameSchedule(a, b *store.Digest) bool {
	return a.IntervalSeconds == b.IntervalSeconds && a.TimeZone == b.TimeZone &&
		strings.Join(a.Times, ",") == strings.Join(b.Times, ",") && equalInts(a.Weekdays, b.Weekdays)
}

func equalInts(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (x *digestService) DeleteDigest(ctx context.Context, req *reagentv1.DeleteDigestRequest) (*reagentv1.DeleteDigestResponse, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	// Its runs go with it; one still going is stopped.
	runs, err := x.s.store.ListDigestRuns(ctx, org.ID, req.GetId(), 10)
	if err != nil {
		return nil, err
	}
	if err := x.s.store.DeleteDigest(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	for _, run := range runs {
		if run.Active() {
			x.s.runs.stop(run.ID)
		}
	}
	return &reagentv1.DeleteDigestResponse{}, nil
}

func (x *digestService) RunDigest(ctx context.Context, req *reagentv1.RunDigestRequest) (*reagentv1.RunDigestResponse, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	d, err := x.s.store.GetDigest(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	// Reading every repository can take longer than a request may, so the
	// look runs on its own, under the same claim the schedule takes.
	claimed, err := x.s.store.ClaimDigest(ctx, d.ID, digestLease)
	if err != nil {
		return nil, err
	}
	if !claimed {
		return nil, status.Error(codes.FailedPrecondition, "this digest is being looked at, or a run of it is in progress; wait for it")
	}
	by := currentUser(ctx).Login
	go func() {
		// Detached from the request, which is answered now, but not from the
		// server: shutting down ends the look like the schedule's.
		ctx, cancel := context.WithTimeout(store.AsSystem(x.s.baseContext()), digestLease)
		defer cancel()
		run, message, err := x.s.lookDigest(ctx, d, store.TriggerManual)
		switch {
		case err != nil:
			x.s.log.Warn("digest look failed", "digest", d.Name, "by", by, "error", err)
		case run != nil:
			_ = x.s.store.AppendRunLog(ctx, run.ID, "phase", "Started by "+by)
		default:
			x.s.log.Info("digest look found nothing", "digest", d.Name, "by", by, "message", message)
		}
	}()
	return &reagentv1.RunDigestResponse{
		Message: fmt.Sprintf("looking at %d repositories; a run appears under Runs when there is something to say", len(d.Repositories)),
	}, nil
}

func (x *digestService) ListDigestItems(ctx context.Context, req *reagentv1.ListDigestItemsRequest) (*reagentv1.ListDigestItemsResponse, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	// Establishes that the digest belongs to this org before reading its items.
	d, err := x.s.store.GetDigest(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	items, err := x.s.store.ListDigestItems(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	resp := &reagentv1.ListDigestItemsResponse{}
	// Newest first; what the server merely remembers is not shown.
	for i := len(items) - 1; i >= 0 && len(resp.Items) < digestMaxItems; i-- {
		if items[i].Kind != itemMemory {
			resp.Items = append(resp.Items, digestItemPB(items[i]))
		}
	}
	return resp, nil
}

func (x *digestService) ListDigestDeliveries(ctx context.Context, req *reagentv1.ListDigestDeliveriesRequest) (*reagentv1.ListDigestDeliveriesResponse, error) {
	org, err := x.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	deliveries, err := x.s.store.ListDigestDeliveries(ctx, org.ID, req.GetId(), digestMaxDeliveries)
	if err != nil {
		return nil, err
	}
	resp := &reagentv1.ListDigestDeliveriesResponse{}
	for _, d := range deliveries {
		resp.Deliveries = append(resp.Deliveries, digestDeliveryPB(d))
	}
	return resp, nil
}
