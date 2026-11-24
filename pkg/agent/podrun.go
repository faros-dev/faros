package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	reagentv1 "github.com/railgrid/reagent/api/gen/reagent/v1"
	"github.com/railgrid/reagent/pkg/runner"
)

// RunPod is what a pod started by the agent runs: collect the job from the
// agent, review it here, report back, exit. Everything it needs comes from
// the environment the agent set.
func RunPod(ctx context.Context, log *slog.Logger) error {
	agentURL, token, ca := os.Getenv(EnvAgentURL), os.Getenv(EnvJobToken), os.Getenv(EnvAgentCA)
	if agentURL == "" || token == "" || ca == "" {
		return fmt.Errorf("%s, %s and %s must be set; this command is run by the cluster agent, not by hand", EnvAgentURL, EnvJobToken, EnvAgentCA)
	}
	// The token and the job after it carry credentials. They must not be
	// inherited by the harness, which reads untrusted code.
	os.Unsetenv(EnvJobToken)

	workDir := os.Getenv("REAGENT_WORK_DIR")
	if workDir == "" {
		workDir = os.TempDir()
	}
	return runPod(ctx, agentURL, token, ca, workDir, log)
}

// runJob reviews a job in this process. A variable so tests can stand in for
// the review itself.
var runJob = func(ctx context.Context, workDir string, job *reagentv1.JobAssignment, sink interface {
	Send(*reagentv1.RunMessage) error
}) error {
	return runner.RunJob(ctx, workDir, job, sink)
}

func runPod(ctx context.Context, agentURL, token, ca, workDir string, log *slog.Logger) error {

	u, err := url.Parse(agentURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("%s is not an https URL", EnvAgentURL)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	// Trust exactly the agent that started this pod.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return fmt.Errorf("%s holds no certificate", EnvAgentCA)
	}
	conn, err := grpc.NewClient(net.JoinHostPort(u.Hostname(), port),
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13})))
	if err != nil {
		return err
	}
	defer conn.Close()
	client := reagentv1.NewAgentPodServiceClient(conn)
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)

	job, err := client.Fetch(ctx, &reagentv1.FetchJobRequest{}, grpc.WaitForReady(true))
	if err != nil {
		return fmt.Errorf("collect the job from the agent: %s", status.Convert(err).Message())
	}
	log.Info("job collected", "run", job.GetRunId())

	report, err := client.Report(ctx)
	if err != nil {
		return fmt.Errorf("open the report stream: %s", status.Convert(err).Message())
	}
	runErr := runJob(ctx, workDir, job, report)
	if _, closeErr := report.CloseAndRecv(); closeErr != nil && runErr == nil {
		runErr = errors.New("report to the agent: " + status.Convert(closeErr).Message())
	}
	if runErr != nil {
		return runErr
	}
	log.Info("run reported", "run", job.GetRunId())
	return nil
}
