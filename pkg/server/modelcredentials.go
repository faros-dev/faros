package server

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/store"
)

const (
	maxModelSecret = 4096
	minModelSecret = 8
)

var modelNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@\[\]-]{0,127}$`)

func modelSecretLabel(id string) string { return "model_credential/" + id + "/secret" }

var authSchemePB = map[string]reagentv1.ModelCredential_AuthScheme{
	store.AuthAPIKey:     reagentv1.ModelCredential_AUTH_SCHEME_API_KEY,
	store.AuthBearer:     reagentv1.ModelCredential_AUTH_SCHEME_BEARER,
	store.AuthOAuthToken: reagentv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN,
}

// authSchemeFromPB also checks the scheme against the endpoint: a subscription
// token signs in to Anthropic itself, so it cannot be paired with a gateway.
func authSchemeFromPB(a reagentv1.ModelCredential_AuthScheme, baseURL string) (string, error) {
	switch a {
	case reagentv1.ModelCredential_AUTH_SCHEME_API_KEY, reagentv1.ModelCredential_AUTH_SCHEME_UNSPECIFIED:
		return store.AuthAPIKey, nil
	case reagentv1.ModelCredential_AUTH_SCHEME_BEARER:
		return store.AuthBearer, nil
	case reagentv1.ModelCredential_AUTH_SCHEME_OAUTH_TOKEN:
		if baseURL != "" {
			return "", status.Error(codes.InvalidArgument, "a Claude subscription token works only with the Anthropic API: leave the base URL empty")
		}
		return store.AuthOAuthToken, nil
	}
	return "", status.Error(codes.InvalidArgument, "auth_scheme must be AUTH_SCHEME_API_KEY, AUTH_SCHEME_BEARER or AUTH_SCHEME_OAUTH_TOKEN")
}

// modelCredentialPB never includes the secret: there is no field for it.
func modelCredentialPB(c *store.ModelCredential) *reagentv1.ModelCredential {
	return &reagentv1.ModelCredential{
		Id:          c.ID,
		Name:        c.Name,
		Kind:        reagentv1.ModelCredential_KIND_ANTHROPIC,
		BaseUrl:     c.BaseURL,
		AuthScheme:  authSchemePB[c.AuthScheme],
		Model:       c.Model,
		SecretHint:  c.SecretHint,
		IsDefault:   c.IsDefault,
		CreatedAt:   ts(c.CreatedAt),
		UpdatedAt:   ts(c.UpdatedAt),
		LastUsedAt:  tsPtr(c.LastUsedAt),
		RuleCount:   c.RuleCount,
		RunnerCount: c.RunnerCount,
	}
}

// validModelEndpoint checks the parts of a credential other than its secret.
// The server never connects to base_url itself; only the org's runners do.
func validModelEndpoint(name, baseURL, model string) (string, string, string, error) {
	name, err := validName(name, "credential")
	if err != nil {
		return "", "", "", err
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL != "" {
		u, err := url.Parse(baseURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", "", "", status.Error(codes.InvalidArgument, "base URL must look like https://gateway.example.com, without credentials or a query")
		}
	}
	model = strings.TrimSpace(model)
	if model != "" && !modelNameRE.MatchString(model) {
		return "", "", "", status.Error(codes.InvalidArgument, "model must be a model identifier such as claude-sonnet-5-5")
	}
	return name, baseURL, model, nil
}

func validModelSecret(secret string) (string, error) {
	secret = strings.TrimSpace(secret)
	if len(secret) < minModelSecret || len(secret) > maxModelSecret || strings.ContainsAny(secret, " \t\r\n") {
		return "", status.Errorf(codes.InvalidArgument, "the key must be %d-%d characters without spaces", minModelSecret, maxModelSecret)
	}
	return secret, nil
}

func secretHint(secret string) string { return secret[len(secret)-4:] }

func (p *providerService) requireBox() error {
	if p.s.box == nil {
		return status.Error(codes.FailedPrecondition, "set an encryption key on the server before storing model credentials (--encryption-key)")
	}
	return nil
}

func (p *providerService) ListModelCredentials(ctx context.Context, req *reagentv1.ListModelCredentialsRequest) (*reagentv1.ListModelCredentialsResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleMember)
	if err != nil {
		return nil, err
	}
	creds, err := p.s.store.ListModelCredentials(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	resp := &reagentv1.ListModelCredentialsResponse{}
	for _, c := range creds {
		resp.Credentials = append(resp.Credentials, modelCredentialPB(c))
	}
	return resp, nil
}

func (p *providerService) CreateModelCredential(ctx context.Context, req *reagentv1.CreateModelCredentialRequest) (*reagentv1.ModelCredential, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := p.requireBox(); err != nil {
		return nil, err
	}
	if k := req.GetKind(); k != reagentv1.ModelCredential_KIND_ANTHROPIC && k != reagentv1.ModelCredential_KIND_UNSPECIFIED {
		return nil, status.Error(codes.InvalidArgument, "kind must be KIND_ANTHROPIC")
	}
	name, baseURL, model, err := validModelEndpoint(req.GetName(), req.GetBaseUrl(), req.GetModel())
	if err != nil {
		return nil, err
	}
	scheme, err := authSchemeFromPB(req.GetAuthScheme(), baseURL)
	if err != nil {
		return nil, err
	}
	secret, err := validModelSecret(req.GetSecret())
	if err != nil {
		return nil, err
	}
	id, err := p.s.store.NewID(ctx)
	if err != nil {
		return nil, err
	}
	userID := currentUser(ctx).ID
	c, err := p.s.store.InsertModelCredential(ctx, &store.ModelCredential{
		ID: id, OrgID: org.ID, Name: name, Kind: store.ModelKindAnthropic, BaseURL: baseURL, AuthScheme: scheme,
		Model: model, EncSecret: p.s.box.Seal([]byte(secret), modelSecretLabel(id)), SecretHint: secretHint(secret),
		IsDefault: req.GetIsDefault(), CreatedBy: &userID,
	})
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a credential named %q already exists", name)
	}
	if err != nil {
		return nil, err
	}
	return modelCredentialPB(c), nil
}

func (p *providerService) UpdateModelCredential(ctx context.Context, req *reagentv1.UpdateModelCredentialRequest) (*reagentv1.ModelCredential, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := p.requireBox(); err != nil {
		return nil, err
	}
	current, err := p.s.store.GetModelCredential(ctx, org.ID, req.GetId())
	if err != nil {
		return nil, err
	}
	name, baseURL, model, err := validModelEndpoint(req.GetName(), req.GetBaseUrl(), req.GetModel())
	if err != nil {
		return nil, err
	}
	scheme, err := authSchemeFromPB(req.GetAuthScheme(), baseURL)
	if err != nil {
		return nil, err
	}
	update := &store.ModelCredential{
		ID: current.ID, OrgID: org.ID, Name: name, BaseURL: baseURL, AuthScheme: scheme, Model: model,
		IsDefault: req.GetIsDefault(),
	}
	if strings.TrimSpace(req.GetSecret()) != "" {
		secret, err := validModelSecret(req.GetSecret())
		if err != nil {
			return nil, err
		}
		update.EncSecret, update.SecretHint = p.s.box.Seal([]byte(secret), modelSecretLabel(current.ID)), secretHint(secret)
	} else if baseURL != current.BaseURL {
		// Pointing a stored key at a different host would hand it to whoever
		// runs that host. Changing the endpoint requires entering the key again.
		return nil, status.Error(codes.InvalidArgument, "enter the key again to change the base URL")
	}
	c, err := p.s.store.UpdateModelCredential(ctx, update)
	if errors.Is(err, store.ErrConflict) {
		return nil, status.Errorf(codes.AlreadyExists, "a credential named %q already exists", name)
	}
	if err != nil {
		return nil, err
	}
	return modelCredentialPB(c), nil
}

func (p *providerService) DeleteModelCredential(ctx context.Context, req *reagentv1.DeleteModelCredentialRequest) (*reagentv1.DeleteModelCredentialResponse, error) {
	org, err := p.s.orgAccess(ctx, req.GetOrg(), store.RoleAdmin)
	if err != nil {
		return nil, err
	}
	if err := p.s.store.DeleteModelCredential(ctx, org.ID, req.GetId()); err != nil {
		return nil, err
	}
	return &reagentv1.DeleteModelCredentialResponse{}, nil
}

// modelAccess opens a run's model credential for handing to the runner. It
// returns nil when the run uses the runner's own login.
// runnerCredential settles which credential a run uses now that runner has
// taken it: the rule's, else the runner's, else the org's default. It updates
// run and its row when the answer differs from what the run was queued with.
func (s *Server) runnerCredential(ctx context.Context, run *store.Run, runner *store.Runner) error {
	if run.ModelCredentialSource == store.CredentialRule {
		return nil
	}
	var id *string
	name, source := "", ""
	switch {
	case runner.ModelCredentialID != nil:
		c, err := s.store.GetModelCredential(ctx, run.OrgID, *runner.ModelCredentialID)
		if err != nil {
			return err
		}
		id, name, source = &c.ID, c.Name, store.CredentialRunner
	case run.ModelCredentialSource == store.CredentialRunner:
		// Left by a runner that had the run before and lost it: back to the
		// org's default.
		c, err := s.store.DefaultModelCredential(ctx, run.OrgID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if c != nil {
			id, name, source = &c.ID, c.Name, store.CredentialDefault
		}
	default:
		return nil
	}
	if err := s.store.SetRunModelCredential(ctx, run.ID, id, name, source); err != nil {
		return err
	}
	run.ModelCredentialID, run.ModelCredentialName, run.ModelCredentialSource = id, name, source
	return nil
}

func (s *Server) modelAccess(ctx context.Context, run *store.Run) (*reagentv1.ModelAccess, error) {
	if run.ModelCredentialID == nil {
		if run.ModelCredentialName != "" {
			// Falling back to whatever the runner is logged in to would run
			// the review on a different account than the org chose.
			return nil, errors.New("the model credential " + run.ModelCredentialName + " was deleted after this review was queued")
		}
		return nil, nil
	}
	if s.box == nil {
		return nil, errors.New("the server has no encryption key, so the model credential cannot be read")
	}
	c, err := s.store.GetModelCredential(ctx, run.OrgID, *run.ModelCredentialID)
	if err != nil {
		return nil, errors.New("the model credential " + run.ModelCredentialName + " could not be loaded")
	}
	secret, err := s.box.Open(c.EncSecret, modelSecretLabel(c.ID))
	if err != nil {
		return nil, errors.New("the model credential " + c.Name + " could not be decrypted; was the server's encryption key changed?")
	}
	if err := s.store.ModelCredentialUsed(ctx, c.ID); err != nil {
		s.log.Warn("could not record model credential use", "error", err)
	}
	return &reagentv1.ModelAccess{
		Kind: c.Kind, BaseUrl: c.BaseURL, Secret: string(secret), AuthScheme: c.AuthScheme, Model: c.Model,
	}, nil
}
