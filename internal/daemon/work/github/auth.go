package github

import (
	"bytes"
	"context"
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
	var client *remote.Client
	if ok {
		token, err := r.ghToken(ctx, path)
		if err != nil {
			var failure *remote.Error
			if !errors.As(err, &failure) || failure.Code != "credential_missing" {
				return err
			}
		} else {
			client, err = remote.NewClient(remote.Credential{Kind: "github", URL: r.config.URL, Token: token})
			if err != nil {
				return err
			}
		}
	}
	if client == nil {
		if r.config.TokenFile == "" {
			return &remote.Error{Code: "credential_missing"}
		}
		var err error
		client, err = remote.CredentialClient(r.config.TokenFile, r.config.URL, "github")
		if err != nil {
			return err
		}
	}
	defer client.HTTP.CloseIdleConnections()
	if r.env.HTTP != nil {
		client.HTTP = r.env.HTTP
	}
	client.Now = r.env.Now
	return client.GraphQL(ctx, query, vars, out)
}

// gh retrieves a local credential only; every network request uses remote.Client.
func (r *Reader) ghToken(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remote.RequestTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, path, "auth", "token", "--hostname", "github.com")
	command.Dir, command.Env = r.env.Checkout, r.ghEnviron()
	command.WaitDelay = time.Second
	stdout := &tokenBuffer{cancel: cancel}
	command.Stdout, command.Stderr = stdout, io.Discard
	err := command.Run()
	if stdout.exceeded {
		return "", &remote.Error{Code: "credential_refused"}
	}
	if ctx.Err() != nil {
		return "", &remote.Error{Code: "unreachable"}
	}
	if err != nil {
		return "", &remote.Error{Code: "credential_missing"}
	}
	token := strings.TrimSpace(stdout.data.String())
	if token == "" {
		return "", &remote.Error{Code: "credential_missing"}
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", &remote.Error{Code: "credential_refused"}
	}
	return token, nil
}

func (r *Reader) ghEnviron() []string {
	base := r.env.Environ
	if base == nil {
		base = os.Environ()
	}
	result := make([]string, 0, len(base)+3)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(key) {
		case "GH_HOST", "GH_PROMPT_DISABLED", "GH_PAGER", "GH_DEBUG", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			continue
		}
		result = append(result, entry)
	}
	return append(result, "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "GH_PAGER=cat")
}

type tokenBuffer struct {
	data     bytes.Buffer
	cancel   context.CancelFunc
	exceeded bool
}

func (b *tokenBuffer) Write(data []byte) (int, error) {
	if b.data.Len()+len(data) > remote.MaxCredentialBytes {
		b.exceeded = true
		b.cancel()
		return 0, io.ErrShortBuffer
	}
	return b.data.Write(data)
}
