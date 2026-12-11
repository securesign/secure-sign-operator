package expiry

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const maxRepositoryFileSize = 8 << 20

func newHTTPRepository(address string, transport http.RoundTripper) (readRepositoryFile, error) {
	base, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("parse repository URL: %w", err)
	}
	if (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("repository URL must be an absolute HTTP or HTTPS URL without credentials, query, or fragment")
	}

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return func(ctx context.Context, name string) ([]byte, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath(name).String(), nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Cache-Control", "no-cache")
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("repository returned HTTP %d", response.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, maxRepositoryFileSize+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxRepositoryFileSize {
			return nil, fmt.Errorf("repository file exceeds %d bytes", maxRepositoryFileSize)
		}
		return data, nil
	}, nil
}
