package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// maxErrorBody bounds how much of a failed response goes into an error.
const maxErrorBody = 512

// client is a minimal GitHub REST client: JSON in and out, Link pagination.
type client struct {
	base string
	http *http.Client
}

// APIError is a non-2xx answer from GitHub.
type APIError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s: %d %s", e.Method, e.Path, e.Status, e.Body)
}

func isNotFound(err error) bool {
	e, ok := err.(*APIError)
	return ok && e.Status == http.StatusNotFound
}

// do performs one request and returns the response body and headers. path is
// relative to the API base unless it is already an absolute URL (a Link).
func (c *client) do(ctx context.Context, bearer, method, path string, body any, accept string) ([]byte, http.Header, error) {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rd = bytes.NewReader(data)
	}
	url := path
	if !strings.HasPrefix(path, "http") {
		url = c.base + path
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, nil, err
	}
	if accept == "" {
		accept = "application/vnd.github+json"
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode/100 != 2 {
		msg := string(data)
		if len(msg) > maxErrorBody {
			msg = msg[:maxErrorBody]
		}
		return nil, nil, &APIError{Method: method, Path: path, Status: resp.StatusCode, Body: msg}
	}
	return data, resp.Header, nil
}

// send performs a JSON request and decodes the answer into out, if given.
func (c *client) send(ctx context.Context, bearer, method, path string, body, out any) error {
	data, _, err := c.do(ctx, bearer, method, path, body, "")
	if err != nil {
		return err
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// getAll follows Link headers and collects every page of a list endpoint.
// pick extracts the items from one page's body (a bare array, or an object
// that wraps one).
func getAll[T any](ctx context.Context, c *client, bearer, path string, pick func([]byte) ([]T, error)) ([]T, error) {
	var all []T
	for next := path; next != ""; {
		data, hdr, err := c.do(ctx, bearer, "GET", next, nil, "")
		if err != nil {
			return nil, err
		}
		items, err := pick(data)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		next = ""
		if m := nextLink.FindStringSubmatch(hdr.Get("Link")); m != nil {
			next = m[1]
		}
	}
	return all, nil
}

func array[T any](data []byte) ([]T, error) {
	var items []T
	return items, json.Unmarshal(data, &items)
}

func newHTTPClient() *http.Client { return &http.Client{Timeout: 60 * time.Second} }

func unmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
