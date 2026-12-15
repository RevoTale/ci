package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound identifies a missing GitHub resource.
var ErrNotFound = errors.New("GitHub resource not found")

var (
	errGitHub = errors.New("unexpected GitHub response")
	errInput  = errors.New("invalid GitHub release input")
)

// GitHub scopes every request to a single repository.
type GitHub struct {
	transport         http.RoundTripper
	Repo, Base, Token string
}

const (
	githubPageSize = 100
	githubTimeout  = 10 * time.Minute
	githubAPI      = "https://api.github.com/repos/"
	uploadAPI      = "https://uploads.github.com/repos/"
)

// Do sends a repository-relative API request and decodes a JSON response.
func (g *GitHub) Do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader

	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encode GitHub request: %w", err)
		}

		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, githubAPI, body)
	if err != nil {
		return fmt.Errorf("create GitHub request: %w", err)
	}

	req.URL.Path, req.URL.RawQuery, _ = strings.Cut(req.URL.Path+g.Repo+path, "?")
	req.Header.Set("Content-Type", "application/json")

	return g.send(req, out)
}

// Lookup accepts only direct commit refs. Annotated and conflicting refs are never moved.
func (g *GitHub) Lookup(ctx context.Context, tag string) (string, error) {
	if !ValidTag(tag) {
		return "", errInput
	}

	sha, err := g.ref(ctx, "tags/"+tag)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}

	return sha, err
}

// Create only creates a lightweight tag. EnsureTag re-reads it after every attempt.
func (g *GitHub) Create(ctx context.Context, tag, sha string) error {
	if !ValidTag(tag) || !commitSHA(sha) {
		return errInput
	}

	payload := map[string]string{"ref": "refs/tags/" + tag, keySHA: sha}

	return g.Do(ctx, http.MethodPost, "/git/refs", payload, nil)
}

func (g *GitHub) send(req *http.Request, out any) error {
	validRepo := regexp.MustCompile(`^[a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+$`)

	if g.Token == "" || !validRepo.MatchString(g.Repo) || !strings.HasPrefix(req.URL.Path, "/repos/"+g.Repo+"/") {
		return errInput
	}

	return g.sendAuthenticated(req, out)
}

func (g *GitHub) sendAuthenticated(req *http.Request, out any) error {
	if req.URL.Scheme != "https" || (req.URL.Host != "api.github.com" && req.URL.Host != "uploads.github.com") {
		return errInput
	}

	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")

	client := &http.Client{Transport: g.transport, Timeout: githubTimeout, CheckRedirect: noRedirect}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("call GitHub: %w", err)
	}

	readErr := decodeGitHub(resp, out)
	if err := resp.Body.Close(); err != nil {
		return fmt.Errorf("close GitHub response: %w", err)
	}

	return readErr
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func decodeGitHub(resp *http.Response, out any) error {
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: HTTP %d", errGitHub, resp.StatusCode)
	}

	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("decode GitHub response: %w", err)
		}
	}

	return nil
}

func githubList[T any](ctx context.Context, client *GitHub, path string) ([]T, error) {
	var items []T

	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}

	for page := 1; ; page++ {
		var batch []T

		query := separator + "per_page=" + strconv.Itoa(githubPageSize) + "&page=" + strconv.Itoa(page)
		if err := client.Do(ctx, http.MethodGet, path+query, nil, &batch); err != nil {
			return nil, err
		}

		items = append(items, batch...)
		if len(batch) < githubPageSize {
			return items, nil
		}
	}
}

// ValidTag accepts stable semantic versions with the release prefix.
func ValidTag(tag string) bool {
	return regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`).MatchString(tag)
}

func commitSHA(sha string) bool {
	return regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha)
}

func (g *GitHub) ref(ctx context.Context, name string) (string, error) {
	var ref struct {
		Ref    string
		Object struct{ Type, SHA string }
	}

	if err := g.Do(ctx, http.MethodGet, "/git/ref/"+name, nil, &ref); err != nil {
		return "", err
	}

	if ref.Ref != "refs/"+name || ref.Object.Type != "commit" || !commitSHA(ref.Object.SHA) {
		return "", errGitHub
	}

	return ref.Object.SHA, nil
}
