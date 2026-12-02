package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/railgrid/reagent/pkg/store"
)

// A digest's message is an outbound request from the control plane to an
// address a tenant typed in, with a body a model wrote. The address is checked
// when saved and again when dialled, so that neither a name that resolves to
// the server's own network nor a redirect to it gets a request.
const (
	digestDeliveryAttempts = 3
	digestDeliveryTimeout  = 20 * time.Second
	// digestResponseKept bounds how much of the webhook's answer is stored.
	digestResponseKept = 500
)

// Webhook headers.
const (
	digestSignatureHeader = "X-Reagent-Signature-256"
	digestEventHeader     = "X-Reagent-Event"
	digestDeliveryHeader  = "X-Reagent-Delivery"
)

func digestSecretLabel(id string) string { return "digest/" + id + "/webhook_secret" }

// validateWebhookURL checks an address a digest may be sent to and returns it
// normalised. Without allowPrivate it must be https and must not name the
// local machine or a private network.
func validateWebhookURL(raw string, allowPrivate bool) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("the webhook URL must be an absolute http(s) URL")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowPrivate {
			return "", errors.New("the webhook URL must use https; the server allows http only with --webhook-allow-private")
		}
	default:
		return "", errors.New("the webhook URL must be an absolute http(s) URL")
	}
	if u.User != nil {
		return "", errors.New("the webhook URL must not carry credentials")
	}
	if u.Fragment != "" {
		return "", errors.New("the webhook URL must not have a fragment")
	}
	host := u.Hostname()
	if !allowPrivate {
		if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
			return "", errors.New("the webhook URL must not point at the local machine")
		}
		if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && privateAddr(ip) {
			return "", errors.New("the webhook URL must not point at a private or local address")
		}
	}
	return u.String(), nil
}

// privateAddr reports whether an address is not a public one: loopback,
// private, link-local, unspecified, multicast or shared address space.
func privateAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.Is4() {
		b := ip.As4()
		// 100.64.0.0/10, shared address space; 192.0.0.0/24; 0.0.0.0/8.
		return (b[0] == 100 && b[1]&0xc0 == 64) || (b[0] == 192 && b[1] == 0 && b[2] == 0) || b[0] == 0
	}
	// Unique local addresses, fc00::/7, are IsPrivate; documentation and
	// discard prefixes are not reachable anyway.
	return false
}

// newWebhookClient is an HTTP client that follows no redirect and, unless
// allowPrivate, refuses to dial an address that is not public, whatever name
// resolved to it.
func newWebhookClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	transport := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: digestDeliveryTimeout,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				if !allowPrivate && privateAddr(ip) {
					lastErr = fmt.Errorf("%s resolves to %s, which is not a public address", host, ip)
					continue
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = fmt.Errorf("%s has no address", host)
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Timeout:   digestDeliveryTimeout,
		Transport: transport,
		// A redirect could point anywhere, including inside.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// webhookClient is the server's client for digest webhooks.
func (s *Server) webhookClient() *http.Client {
	s.webhookOnce.Do(func() {
		if s.webhooks == nil {
			s.webhooks = newWebhookClient(s.cfg.WebhookAllowPrivate)
		}
	})
	return s.webhooks
}

// digestPartGap is the pause between the messages of one digest, which
// keeps a burst within what Discord lets a webhook post.
var digestPartGap = 500 * time.Millisecond

// maxRetryAfter bounds how long a webhook's "come back later" is honoured.
const maxRetryAfter = 30 * time.Second

// deliverDigest POSTs a digest's messages to its webhook in order, each tried
// a few times, and records every attempt. It stops at the first message that
// cannot be delivered and returns that attempt's error.
func (s *Server) deliverDigest(ctx context.Context, d *store.Digest, run *store.Run, bodies [][]byte) error {
	var secret []byte
	if len(d.EncWebhookSecret) > 0 {
		if s.box == nil {
			return errors.New("the server has no encryption key, so the webhook secret cannot be read")
		}
		var err error
		if secret, err = s.box.Open(d.EncWebhookSecret, digestSecretLabel(d.ID)); err != nil {
			return errors.New("the webhook secret could not be decrypted; was the server's encryption key changed?")
		}
	}
	// The address is checked again: the digest may have been saved by a
	// server with other settings.
	target, err := validateWebhookURL(d.WebhookURL, s.cfg.WebhookAllowPrivate)
	if err != nil {
		return err
	}
	for i, body := range bodies {
		if i > 0 && !sleep(ctx, digestPartGap) {
			return ctx.Err()
		}
		if err := s.deliverOne(ctx, d, run, target, secret, body); err != nil {
			if len(bodies) > 1 {
				return fmt.Errorf("message %d of %d: %w", i+1, len(bodies), err)
			}
			return err
		}
	}
	return nil
}

// deliverOne POSTs one message, trying a few times.
func (s *Server) deliverOne(ctx context.Context, d *store.Digest, run *store.Run, target string, secret, body []byte) error {
	var lastErr error
	var retryAfter time.Duration
	for attempt := 1; attempt <= digestDeliveryAttempts; attempt++ {
		if attempt > 1 {
			wait := time.Duration(1<<(attempt-1)) * 2 * time.Second
			if retryAfter > 0 {
				// The webhook said when; that beats guessing.
				wait = retryAfter
			}
			if !sleep(ctx, wait) {
				return lastErr
			}
		}
		delivery := &store.DigestDelivery{DigestID: d.ID, OrgID: d.OrgID, RunID: &run.ID, Attempt: int32(attempt)}
		lastErr, retryAfter = s.postDigest(ctx, target, secret, run.ID, body, delivery)
		if err := s.store.InsertDigestDelivery(context.WithoutCancel(ctx), delivery); err != nil {
			s.log.Error("could not record a digest delivery", "digest", d.ID, "error", err)
		}
		if lastErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return lastErr
		}
	}
	return lastErr
}

// sleep waits for d, or reports false when ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// postDigest makes one attempt and fills in what the webhook answered.
// retryAfter is how long the webhook asked to wait before trying again, when
// it was rate limiting.
func (s *Server) postDigest(ctx context.Context, target string, secret []byte, runID string, body []byte, delivery *store.DigestDelivery) (err error, retryAfter time.Duration) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(body)))
	if err != nil {
		delivery.Error = err.Error()
		return err, 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "reagent")
	req.Header.Set(digestEventHeader, "digest")
	req.Header.Set(digestDeliveryHeader, runID)
	if len(secret) > 0 {
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		req.Header.Set(digestSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := s.webhookClient().Do(req)
	if err != nil {
		delivery.Error = clip(err.Error(), digestResponseKept)
		return fmt.Errorf("the webhook could not be reached: %s", delivery.Error), 0
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, digestResponseKept))
	delivery.StatusCode = int32(resp.StatusCode)
	delivery.Response = strings.ToValidUTF8(string(answer), "")
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		delivery.Error = "the webhook answered " + resp.Status
		if resp.StatusCode == http.StatusTooManyRequests {
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		}
		return errors.New(delivery.Error), retryAfter
	}
	return nil, 0
}

// parseRetryAfter reads a Retry-After header in seconds, which Discord may
// give with a fraction, bounded; 0 when there is none to read.
func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs * float64(time.Second))
	if d > maxRetryAfter {
		d = maxRetryAfter
	}
	return d
}

// webhookState is what Server keeps for deliveries.
type webhookState struct {
	webhookOnce sync.Once
	webhooks    *http.Client
}
