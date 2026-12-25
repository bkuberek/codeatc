package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
)

func (r *Reader) authenticatedQuery(ctx context.Context, query string, vars map[string]any, out any) error {
	path, ok := "", false
	if r.env.GhPath != nil {
		path, ok = r.env.GhPath()
	} else {
		var err error
		path, err = exec.LookPath("gh")
		ok = err == nil
	}
	if ok {
		auth := exec.CommandContext(ctx, path, "auth", "status", "--hostname", "github.com")
		auth.Dir, auth.Env = r.env.Checkout, r.ghEnviron()
		auth.Stdout, auth.Stderr = io.Discard, io.Discard
		if auth.Run() == nil {
			return r.ghQuery(ctx, path, query, vars, out)
		}
		if ctx.Err() != nil {
			return &remote.Error{Code: "unreachable"}
		}
	}
	if r.config.TokenFile == "" {
		return &remote.Error{Code: "credential_missing"}
	}
	client, err := remote.CredentialClient(r.config.TokenFile, r.config.URL, "github")
	if err != nil {
		return err
	}
	if r.env.HTTP != nil {
		client.HTTP = r.env.HTTP
	}
	client.Now = r.env.Now
	return client.GraphQL(ctx, query, vars, out)
}

func (r *Reader) ghEnviron() []string {
	base := r.env.Environ
	if base == nil {
		base = os.Environ()
	}
	result := make([]string, 0, len(base)+3)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GH_HOST", "GH_PROMPT_DISABLED", "GH_PAGER", "GH_DEBUG":
			continue
		}
		result = append(result, entry)
	}
	return append(result, "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "GH_PAGER=cat")
}

func (r *Reader) ghQuery(ctx context.Context, path, query string, vars map[string]any, out any) error {
	payload, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{query, vars})
	if err != nil {
		return &remote.Error{Code: "invalid"}
	}
	command := exec.CommandContext(ctx, path, "api", "graphql", "--hostname", "github.com", "--input", "-")
	command.Dir, command.Env = r.env.Checkout, r.ghEnviron()
	command.Stdin = bytes.NewReader(payload)
	stdout, stderr := &boundedBuffer{limit: remote.MaxResponseBytes}, &boundedBuffer{limit: 4096}
	command.Stdout, command.Stderr = stdout, stderr
	err = command.Run()
	if stdout.exceeded {
		return &remote.Error{Code: "response_too_large"}
	}
	if ctx.Err() != nil {
		return &remote.Error{Code: "unreachable"}
	}
	if err == nil {
		return remote.DecodeGraphQL(stdout.Bytes(), nil, r.env.Now(), out)
	}
	var failure *remote.Error
	if decodeErr := remote.DecodeGraphQL(stdout.Bytes(), nil, r.env.Now(), out); errors.As(decodeErr, &failure) && failure.Code != "invalid_response" && failure.Code != "not_found" {
		return failure
	}
	// gh's diagnostic text is inspected only for stable categories, never returned.
	diagnostic := strings.ToLower(stderr.String())
	switch {
	case strings.Contains(diagnostic, "rate limit"), strings.Contains(diagnostic, "429"):
		return &remote.Error{Code: "rate_limited", RetryAt: r.env.Now().Add(time.Minute)}
	case strings.Contains(diagnostic, "read:project"), strings.Contains(diagnostic, "403"), strings.Contains(diagnostic, "scope"):
		return &remote.Error{Code: "scope_missing"}
	case strings.Contains(diagnostic, "401"), strings.Contains(diagnostic, "authentication"), strings.Contains(diagnostic, "bad credentials"):
		return &remote.Error{Code: "unauthorized"}
	case strings.Contains(diagnostic, "404"):
		return &remote.Error{Code: "not_found"}
	default:
		return &remote.Error{Code: "unreachable"}
	}
}

type boundedBuffer struct {
	bytes.Buffer
	limit    int
	exceeded bool
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > b.limit {
		b.exceeded = true
		remaining := max(0, b.limit-b.Len())
		_, _ = b.Buffer.Write(data[:remaining])
		return len(data), nil
	}
	return b.Buffer.Write(data)
}
