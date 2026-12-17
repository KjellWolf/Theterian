package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// Client reads public or token-authenticated GitHub repositories without mutating GitHub.
type Client struct {
	HTTPClient *http.Client
	APIBase    string
	Token      string
}

type fileEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

type contentResponse struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
}

type treeResponse struct {
	Tree []fileEntry `json:"tree"`
}

func (c Client) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{}
}

func (c Client) base() string {
	if strings.TrimSpace(c.APIBase) != "" {
		return strings.TrimRight(c.APIBase, "/")
	}
	return "https://api.github.com"
}

func (c Client) request(ctx context.Context, method, target string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "thetherian")
	if c.Token != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	response, err := c.client().Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return nil, fmt.Errorf("github API returned %s", response.Status)
	}
	return response, nil
}

func (c Client) Sync(ctx context.Context, repository, ref string, importRunbook func([]byte) (string, error)) ([]string, error) {
	if !validRepository(repository) || strings.TrimSpace(ref) == "" {
		return nil, fmt.Errorf("repository and ref are required")
	}
	target := c.base() + "/repos/" + repository + "/git/trees/" + url.PathEscape(ref) + "?recursive=1"
	response, err := c.request(ctx, http.MethodGet, target)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var tree treeResponse
	if err := json.NewDecoder(response.Body).Decode(&tree); err != nil {
		return nil, err
	}
	imported := []string{}
	for _, entry := range tree.Tree {
		if entry.Type != "blob" || !isPlaybook(entry.Path) {
			continue
		}
		rawURL := c.base() + "/repos/" + repository + "/contents/" + escapePath(entry.Path) + "?ref=" + url.QueryEscape(ref)
		fileResponse, err := c.request(ctx, http.MethodGet, rawURL)
		if err != nil {
			return imported, fmt.Errorf("%s: %w", entry.Path, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(fileResponse.Body, 4<<20))
		fileResponse.Body.Close()
		if readErr != nil {
			return imported, readErr
		}
		var encoded contentResponse
		if err := json.Unmarshal(body, &encoded); err != nil || encoded.Encoding != "base64" {
			return imported, fmt.Errorf("%s: invalid GitHub content response", entry.Path)
		}
		content, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(encoded.Content, "\n", ""))
		if err != nil {
			return imported, fmt.Errorf("%s: invalid base64 content", entry.Path)
		}
		name, err := importRunbook(content)
		if err != nil {
			return imported, fmt.Errorf("%s: %w", entry.Path, err)
		}
		imported = append(imported, name)
	}
	return imported, nil
}

func escapePath(value string) string {
	parts := strings.Split(value, "/")
	for index := range parts {
		parts[index] = url.PathEscape(parts[index])
	}
	return strings.Join(parts, "/")
}

func validRepository(repository string) bool {
	parts := strings.Split(repository, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != "" && path.Base(repository) == parts[1]
}

func isPlaybook(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}
