package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	gh "github.com/railgrid/reagent/pkg/codeprovider/github"
)

// Prow reports a job as a commit status whose link leads to Deck, Prow's web
// UI. The reviewer needs the job's log to fix what failed, and GitHub does not
// have it. The link on GitHub is taken to be public, as the logs of open
// source projects are, and the log is read from where the link points:
//
//   - Deck serves it as text at "/log?job=<name>&id=<build>", while the job's
//     pod still exists;
//   - for a job whose logs are in a Google Cloud Storage bucket, the bucket
//     has it as build-log.txt.
//
// A status link is written by whoever can set a status on the repository, so
// it must not become a way to make this server read from its own network.
// The log is fetched over https, only from addresses on the public internet,
// which is checked when the connection is made, and redirects are not
// followed. A Prow that wants a login simply yields no log.

const (
	// prowTimeout bounds reading one log.
	prowTimeout = 20 * time.Second
	// maxProwLogRead bounds how much of a log is read to find its end.
	maxProwLogRead = 32 << 20

	// tideContext is the status Prow's merge robot keeps on every pull
	// request. It says whether the pull request may merge (labels, approval),
	// not whether a check passed, and is pending until a person approves.
	tideContext = "tide"
	// needsOKToTest is the label Prow puts on a pull request whose author it
	// does not trust, until a member comments /ok-to-test. No job runs
	// before that.
	needsOKToTest = "needs-ok-to-test"
)

// prowLogURLs returns where the log of a Prow job may be read, given the link
// of its commit status, when the link is a Prow job's and is for the given
// pull request. Links look like
// https://<deck>/view/<storage>/<bucket>/pr-logs/pull/<org>_<repo>/<number>/<job>/<build>.
func prowLogURLs(link, repo string, number int32) []string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 7 || parts[0] != "view" {
		return nil
	}
	job, build := parts[len(parts)-2], parts[len(parts)-1]
	if _, err := strconv.ParseUint(build, 10, 64); err != nil || job == "" {
		return nil
	}
	// The log has to be of a job on this pull request. Prow leaves the
	// repository out of the path for the one it is set up with by default.
	if parts[len(parts)-3] != strconv.Itoa(int(number)) {
		return nil
	}
	if in := parts[len(parts)-4]; in != "pull" && in != strings.Replace(repo, "/", "_", 1) {
		return nil
	}
	urls := []string{"https://" + u.Host + "/log?job=" + url.QueryEscape(job) + "&id=" + url.QueryEscape(build)}
	if parts[1] == "gs" || parts[1] == "gcs" {
		object := (&url.URL{Path: "/" + strings.Join(parts[2:], "/") + "/build-log.txt"}).EscapedPath()
		urls = append(urls, "https://storage.googleapis.com"+object)
	}
	return urls
}

var carrierGradeNAT = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// publicAddress refuses a connection to anything but an address on the public
// internet. It runs when the connection is made, on the address that was
// resolved, so a name that resolves to an internal address is refused too.
func publicAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || carrierGradeNAT.Contains(ip) {
		return errors.New("not an address on the public internet: " + host)
	}
	return nil
}

// prowClient reads logs: from public addresses only, without a proxy that
// would hide the address from that check, and without following redirects,
// since a Deck behind a login answers with one and the login page is not a
// log.
var prowClient = &http.Client{
	Timeout: prowTimeout,
	Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, Control: publicAddress}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConns:        4,
		IdleConnTimeout:     30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// prowLog returns the end of the log of a failed check, at most maxBytes of
// it, when the check is a Prow job on the given pull request whose log is
// public. ok is false when it is not, or when the log could not be read.
func (s *Server) prowLog(ctx context.Context, check gh.Check, repo string, number int32, maxBytes int) (text string, ok bool) {
	for _, target := range prowLogURLs(check.URL, repo, number) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "reagent")
		resp, err := prowClient.Do(req)
		if err != nil {
			s.log.Info("could not read a job's log", "check", check.Name, "url", target, "error", err)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxProwLogRead))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || err != nil || len(data) == 0 {
			// Deck forgets a job's pod after a day or so; a login in front
			// of it answers with a redirect.
			s.log.Info("a job's log is not public here", "check", check.Name, "url", target, "status", resp.StatusCode)
			continue
		}
		if len(data) > maxBytes {
			data = data[len(data)-maxBytes:]
			if i := strings.IndexByte(string(data), '\n'); i >= 0 {
				data = data[i+1:]
			}
		}
		return strings.ToValidUTF8(string(data), ""), true
	}
	return "", false
}
