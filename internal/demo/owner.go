package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
)

// ownerClient is the owner's browser as the demo needs it: it signs in with the demo's owner token and calls the
// owner routes, with the Host and Origin the local access provider checks (security.md).
type ownerClient struct {
	base   string // the console's public URL, which Host and Origin name
	dial   string // the loopback address it listens on
	client *http.Client
	cookie *http.Cookie
}

func newOwnerClient(ctx context.Context, base, listen, token string) (*ownerClient, error) {
	o := &ownerClient{base: base, dial: "http://" + listen, client: &http.Client{Timeout: 30 * time.Second}}
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := o.do(ctx, http.MethodPost, "/v1/session", map[string]string{"token": token})
		if err == nil {
			for _, c := range resp.Cookies() {
				if c.Name == console.SessionCookie {
					o.cookie = c
				}
			}
			_ = resp.Body.Close()
			if o.cookie != nil {
				return o, nil
			}
			err = fmt.Errorf("sign-in answered %s", resp.Status)
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, fmt.Errorf("the demo could not sign in to its console: %w", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (o *ownerClient) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, o.dial+path, reader)
	if err != nil {
		return nil, err
	}
	req.Host = strings.TrimPrefix(strings.TrimPrefix(o.base, "http://"), "https://")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Origin", o.base)
	}
	if o.cookie != nil {
		req.AddCookie(o.cookie)
	}
	return o.client.Do(req)
}

// call makes one request and decodes a 2xx answer into out; any other answer is an error with the console's body.
func (o *ownerClient) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := o.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (o *ownerClient) get(ctx context.Context, path string) ([]byte, error) {
	var raw json.RawMessage
	err := o.call(ctx, http.MethodGet, path, nil, &raw)
	return raw, err
}

func (o *ownerClient) stop(ctx context.Context, lane string) error {
	return o.call(ctx, http.MethodPost, "/v1/sessions/"+lane+"/stop", map[string]any{}, nil)
}

func (o *ownerClient) approvalState(ctx context.Context, id string) (string, error) {
	var out struct {
		Approval struct {
			State string `json:"state"`
		} `json:"approval"`
		State string `json:"state"`
	}
	if err := o.call(ctx, http.MethodGet, "/v1/approvals/"+id, nil, &out); err != nil {
		return "", err
	}
	if out.Approval.State != "" {
		return out.Approval.State, nil
	}
	return out.State, nil
}

// readGitHead reads the HEAD of a checkout or of a worktree, whose .git is a file that names its directory.
func readGitHead(dir string) string {
	git := filepath.Join(dir, ".git")
	info, err := os.Stat(git)
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		raw, err := os.ReadFile(git)
		if err != nil {
			return ""
		}
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir: ")
		if !ok {
			return ""
		}
		if !filepath.IsAbs(gitdir) {
			gitdir = filepath.Join(dir, gitdir)
		}
		git = gitdir
	}
	raw, err := os.ReadFile(filepath.Join(git, "HEAD"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
