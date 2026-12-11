package expiry

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type repositoryTransport func(*http.Request) (*http.Response, error)

func (transport repositoryTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestMetricsReadPublicationOverHTTP(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := repositoryFixture(t, true, now, map[string][]authority{"timestampAuthorities": {newAuthority(t, now)}})
	server := http.StripPrefix("/published", http.FileServerFS(repo))
	readFile, err := newHTTPRepository("http://tuf.example.svc:8080/published/", repositoryTransport(
		func(request *http.Request) (*http.Response, error) {
			if request.Method != http.MethodGet || request.URL.Host != "tuf.example.svc:8080" {
				t.Errorf("unexpected request %s %s", request.Method, request.URL)
			}
			if request.Header.Get("Cache-Control") != "no-cache" {
				t.Error("repository requests should revalidate cached responses")
			}
			if _, ok := request.Context().Deadline(); !ok {
				t.Error("repository request has no collection deadline")
			}
			recorder := httptest.NewRecorder()
			server.ServeHTTP(recorder, request)
			return recorder.Result(), nil
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	handler := metricsHandler(readFile, "example")
	body := scrape(t, handler)
	if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} 1`) ||
		strings.Count(body, `kind="metadata"`) != 4 ||
		!strings.Contains(body, `component="tsa",kind="certificate"`) {
		t.Fatalf("scrape did not report the published deadlines:\n%s", body)
	}

	// Apache can still serve the files even if a concurrent publication changed
	// one of them. The exporter must discard that mixed view.
	repo["7.snapshot.json"].Data[0] = ' '
	body = scrape(t, handler)
	if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} 0`) ||
		strings.Contains(body, ExpirationMetric+"{") {
		t.Fatalf("scrape accepted inconsistent metadata:\n%s", body)
	}
}

func TestHTTPRepositoryRejectsRedirect(t *testing.T) {
	readFile, err := newHTTPRepository("http://tuf.example.svc:8080", repositoryTransport(
		func(request *http.Request) (*http.Response, error) {
			if request.URL.Host != "tuf.example.svc:8080" {
				t.Errorf("followed redirect to %s", request.URL)
			}
			recorder := httptest.NewRecorder()
			http.Redirect(recorder, request, "http://other.example/root.json", http.StatusFound)
			return recorder.Result(), nil
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readFile(t.Context(), "root.json"); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("redirect returned %v, want HTTP 302", err)
	}
}

func TestHTTPRepositoryHonorsCollectionContext(t *testing.T) {
	readFile, err := newHTTPRepository("http://tuf.example.svc:8080", repositoryTransport(
		func(request *http.Request) (*http.Response, error) {
			return nil, request.Context().Err()
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := readFile(ctx, "root.json"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request returned %v", err)
	}
}
