package expiry

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestMetricsReadCurrentPublication(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Hour)
	future := now.Add(12 * time.Hour)
	active := newAuthority(t, past)
	historical := newAuthority(t, past)
	historical.ValidFor.End = past
	pending := newAuthority(t, future)
	pending.ValidFor.Start = future
	tsa := newAuthority(t, future)
	tsa.CertChain.Certificates = append(tsa.CertChain.Certificates, active.CertChain.Certificates[0])

	bundle := map[string][]authority{
		"certificateAuthorities": {active, active, historical, pending},
		"timestampAuthorities":   {tsa},
	}
	repo := repositoryFixture(t, true, past, bundle)
	repo["99.targets.json"] = &fstest.MapFile{Data: []byte("not part of the current publication")}
	repo["99.root.json"] = &fstest.MapFile{Data: []byte("not the current root alias")}
	handler := metricsHandler(filesystemRepository(repo), "example")

	body := scrape(t, handler)
	if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} 1`) {
		t.Fatalf("collection returned unsuccessful metrics:\n%s", body)
	}
	for _, role := range []string{rootRole, timestampRole, snapshotRole, targetsRole} {
		want := `kind="metadata",rhtas_instance="example",role="` + role + `"} ` + strconv.FormatFloat(float64(past.Unix()), 'g', -1, 64)
		if !strings.Contains(body, want) {
			t.Errorf("missing expiration for %s:\n%s", role, body)
		}
	}
	if count := strings.Count(body, `kind="certificate"`); count != 3 {
		t.Errorf("got %d certificate series, want 3 distinct active certificates:\n%s", count, body)
	}
	// The fingerprint identifies the certificate; the subject makes the alert readable.
	if count := strings.Count(body, CommonNameLabel+`="test authority"`); count != 3 {
		t.Errorf("certificate series do not carry the subject common name:\n%s", body)
	}

	// A refresh changes the next scrape and does not retain historical assets.
	next := repositoryFixture(t, true, future, map[string][]authority{"timestampAuthorities": {tsa}})
	clear(repo)
	for name, file := range next {
		repo[name] = file
	}
	body = scrape(t, handler)
	if strings.Contains(body, `component="fulcio"`) ||
		!strings.Contains(body, `role="root"} `+strconv.FormatFloat(float64(future.Unix()), 'g', -1, 64)) {
		t.Fatalf("scrape did not reflect the refreshed repository:\n%s", body)
	}
}

func TestMetricsReadLegacyPEMCertificates(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	expirations := []time.Time{now.Add(time.Hour), now.Add(2 * time.Hour)}
	first := newAuthority(t, expirations[0]).CertChain.Certificates[0]
	second := newAuthority(t, expirations[1]).CertChain.Certificates[0]
	firstPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: first.RawBytes}))
	secondPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: second.RawBytes}))
	badCertificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invalid DER")}))

	for _, tc := range []struct {
		name      string
		authority string
		component string
		chain     string
		success   string
	}{
		{"Fulcio PEM chain", "certificateAuthorities", "fulcio", firstPEM + "\n" + secondPEM, "1"},
		{"TSA PEM chain", "timestampAuthorities", "tsa", firstPEM + secondPEM, "1"},
		{"TSA with invalid DER in PEM", "timestampAuthorities", "tsa", firstPEM + badCertificate + secondPEM, "0"},
		{"TSA with an incomplete PEM block", "timestampAuthorities", "tsa",
			firstPEM + "-----BEGIN CERTIFICATE-----\nbad\n" + secondPEM, "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Publish the first certificate again as DER to verify that the
			// two encodings yield the same fingerprint and deduplicate.
			var chain authority
			legacy := first
			legacy.RawBytes = []byte(tc.chain)
			chain.CertChain.Certificates = append(chain.CertChain.Certificates, legacy, first)
			repo := repositoryFixture(t, false, now, map[string][]authority{tc.authority: {chain}})
			body := scrape(t, metricsHandler(filesystemRepository(repo), "example"))

			if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} `+tc.success) ||
				strings.Count(body, `kind="metadata"`) != 4 ||
				strings.Count(body, `kind="certificate"`) != 2 {
				t.Fatalf("unexpected metrics:\n%s", body)
			}
			for index, raw := range [][]byte{first.RawBytes, second.RawBytes} {
				digest := sha256.Sum256(raw)
				want := `certificate="` + hex.EncodeToString(digest[:]) + `",common_name="test authority",component="` +
					tc.component + `",kind="certificate",rhtas_instance="example",role=""} ` +
					strconv.FormatFloat(float64(expirations[index].Unix()), 'g', -1, 64)
				if !strings.Contains(body, want) {
					t.Errorf("missing certificate matching %s:\n%s", want, body)
				}
			}
		})
	}
}

func TestMetricsReportInconsistentPublication(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := repositoryFixture(t, true, now, nil)
	repo["7.snapshot.json"].Data[0] = ' '

	body := scrape(t, metricsHandler(filesystemRepository(repo), "example"))
	if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} 0`) ||
		strings.Contains(body, `kind="metadata"`) {
		t.Fatalf("scrape reported a mixed publication:\n%s", body)
	}
}

type panickingFS struct{}

func (panickingFS) Open(string) (fs.File, error) { panic("broken repository reader") }

func TestMetricsReportPanicAsCollectionFailure(t *testing.T) {
	body := scrape(t, metricsHandler(filesystemRepository(panickingFS{}), "example"))
	if !strings.Contains(body, CollectionMetric+`{rhtas_instance="example"} 0`) ||
		strings.Contains(body, ExpirationMetric+"{") {
		t.Fatalf("scrape did not report the panic as a collection failure:\n%s", body)
	}
}

func TestServeRetriesWhenAddressIsBusy(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := busy.Addr().String()
	server := &http.Server{Addr: address, Handler: metricsHandler(filesystemRepository(panickingFS{}), "example"), ReadHeaderTimeout: time.Second}
	done := make(chan struct{})
	go func() {
		serve(server, 10*time.Millisecond, 50*time.Millisecond)
		close(done)
	}()

	time.Sleep(100 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("serve returned while the address was busy")
	default:
	}
	_ = busy.Close()

	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get("http://" + address + "/metrics")
		if err == nil {
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not recover after the address was freed: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = server.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after the server was closed")
	}
}

func TestReadDeadlinesReportsMetadataWhenCertificateTargetIsMissing(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := repositoryFixture(t, false, now, map[string][]authority{"timestampAuthorities": {newAuthority(t, now)}})
	delete(repo, "targets/trusted_root.json")

	report, err := readDeadlines(t.Context(), filesystemRepository(repo), now)
	if err == nil || len(report.roles) != 4 || len(report.certificates) != 0 {
		t.Fatalf("got %+v and %v, want the four metadata deadlines and a certificate read error", report, err)
	}
}

func repositoryFixture(t *testing.T, consistent bool, expires time.Time, bundle map[string][]authority) fstest.MapFS {
	t.Helper()
	repo := make(fstest.MapFS)
	targets := metadata{Type: targetsRole, Version: 5, Expires: expires}
	if bundle != nil {
		data := encode(t, bundle)
		ref := newReference(data, 0)
		targets.Targets = map[string]reference{trustedRoot: ref}
		name := trustedRoot
		if consistent {
			name = ref.Hashes["sha256"] + "." + name
		}
		repo["targets/"+name] = &fstest.MapFile{Data: data}
	}
	targetData := encode(t, map[string]metadata{"signed": targets})
	snapshot := metadata{
		Type: snapshotRole, Version: 7, Expires: expires,
		Meta: map[string]reference{"targets.json": newReference(targetData, targets.Version)},
	}
	snapshotData := encode(t, map[string]metadata{"signed": snapshot})
	timestamp := metadata{
		Type: timestampRole, Version: 9, Expires: expires,
		Meta: map[string]reference{"snapshot.json": newReference(snapshotData, snapshot.Version)},
	}
	root := metadata{Type: rootRole, Version: 2, Expires: expires, ConsistentSnapshot: consistent}
	repo["root.json"] = &fstest.MapFile{Data: encode(t, map[string]metadata{"signed": root})}
	repo["timestamp.json"] = &fstest.MapFile{Data: encode(t, map[string]metadata{"signed": timestamp})}
	if consistent {
		repo["7.snapshot.json"] = &fstest.MapFile{Data: snapshotData}
		repo["5.targets.json"] = &fstest.MapFile{Data: targetData}
	} else {
		repo["snapshot.json"] = &fstest.MapFile{Data: snapshotData}
		repo["targets.json"] = &fstest.MapFile{Data: targetData}
	}
	return repo
}

func newReference(data []byte, version int64) reference {
	length := len(data)
	digest := sha256.Sum256(data)
	return reference{Version: version, Length: &length, Hashes: map[string]string{"sha256": hex.EncodeToString(digest[:])}}
}

func encode(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func newAuthority(t *testing.T, expires time.Time) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test authority"},
		NotBefore:    expires.Add(-24 * time.Hour),
		NotAfter:     expires,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	var ca authority
	ca.CertChain.Certificates = append(ca.CertChain.Certificates, struct {
		RawBytes []byte `json:"rawBytes"`
	}{RawBytes: der})
	return ca
}

func scrape(t *testing.T, handler http.Handler) string {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("scrape returned HTTP %d: %s", response.Code, response.Body)
	}
	return response.Body.String()
}
