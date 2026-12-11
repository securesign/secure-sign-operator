package expiry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"path"
	"strconv"
	"time"
)

const (
	rootRole      = "root"
	timestampRole = "timestamp"
	snapshotRole  = "snapshot"
	targetsRole   = "targets"
	trustedRoot   = "trusted_root.json"
)

type reference struct {
	Version int64             `json:"version"`
	Length  *int              `json:"length"`
	Hashes  map[string]string `json:"hashes"`
}

type metadata struct {
	Type               string               `json:"_type"`
	Version            int64                `json:"version"`
	Expires            time.Time            `json:"expires"`
	ConsistentSnapshot bool                 `json:"consistent_snapshot"`
	Meta               map[string]reference `json:"meta"`
	Targets            map[string]reference `json:"targets"`
}

type authority struct {
	ValidFor struct {
		Start time.Time `json:"start"`
		End   time.Time `json:"end"`
	} `json:"validFor"`
	CertChain struct {
		Certificates []struct {
			RawBytes []byte `json:"rawBytes"`
		} `json:"certificates"`
	} `json:"certChain"`
}

type certificate struct {
	component   string
	fingerprint string
	commonName  string
}

type deadlines struct {
	roles        map[string]time.Time
	certificates map[certificate]time.Time
}

type readRepositoryFile func(ctx context.Context, name string) ([]byte, error)

func readDeadlines(ctx context.Context, readFile readRepositoryFile, now time.Time) (deadlines, error) {
	root, rootData, err := readMetadata(ctx, readFile, rootRole, rootRole+".json", reference{})
	if err != nil {
		return deadlines{}, err
	}
	timestamp, timestampData, err := readMetadata(ctx, readFile, timestampRole, timestampRole+".json", reference{})
	if err != nil {
		return deadlines{}, err
	}
	snapshot, err := readReferencedMetadata(ctx, readFile, snapshotRole, timestamp, root.ConsistentSnapshot)
	if err != nil {
		return deadlines{}, err
	}
	targets, err := readReferencedMetadata(ctx, readFile, targetsRole, snapshot, root.ConsistentSnapshot)
	if err != nil {
		return deadlines{}, err
	}
	certs, certErr := readCertificates(ctx, readFile, targets, root.ConsistentSnapshot, now)

	// Legacy publication can replace files in place. Discard a mixed read and
	// let the next scrape collect the newly published view.
	if err := checkUnchanged(ctx, readFile, timestampRole+".json", timestampData); err != nil {
		return deadlines{}, err
	}
	if err := checkUnchanged(ctx, readFile, rootRole+".json", rootData); err != nil {
		return deadlines{}, err
	}
	return deadlines{
		roles: map[string]time.Time{
			rootRole:      root.Expires,
			timestampRole: timestamp.Expires,
			snapshotRole:  snapshot.Expires,
			targetsRole:   targets.Expires,
		},
		certificates: certs,
	}, certErr
}

func readReferencedMetadata(ctx context.Context, readFile readRepositoryFile, role string, parent metadata, consistent bool) (metadata, error) {
	name := role + ".json"
	ref := parent.Meta[name]
	if ref.Version <= 0 {
		return metadata{}, fmt.Errorf("%s metadata has no valid reference to %s", parent.Type, name)
	}
	if consistent {
		name = strconv.FormatInt(ref.Version, 10) + "." + name
	}
	signed, _, err := readMetadata(ctx, readFile, role, name, ref)
	return signed, err
}

func readMetadata(ctx context.Context, readFile readRepositoryFile, role, name string, ref reference) (metadata, []byte, error) {
	data, err := readFile(ctx, name)
	if err != nil {
		return metadata{}, nil, fmt.Errorf("read %s: %w", name, err)
	}
	if err := ref.verify(data); err != nil {
		return metadata{}, nil, fmt.Errorf("check %s: %w", name, err)
	}
	var envelope struct {
		Signed metadata `json:"signed"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return metadata{}, nil, fmt.Errorf("decode %s: %w", name, err)
	}
	signed := envelope.Signed
	if signed.Type != role || signed.Expires.IsZero() || signed.Version <= 0 {
		return metadata{}, nil, fmt.Errorf("%s has an invalid role, expiration or version", name)
	}
	if ref.Version != 0 && signed.Version != ref.Version {
		return metadata{}, nil, fmt.Errorf("%s has version %d, expected %d", name, signed.Version, ref.Version)
	}
	return signed, data, nil
}

func checkUnchanged(ctx context.Context, readFile readRepositoryFile, name string, earlier []byte) error {
	current, err := readFile(ctx, name)
	if err != nil {
		return fmt.Errorf("recheck %s: %w", name, err)
	}
	if !bytes.Equal(earlier, current) {
		return fmt.Errorf("%s changed during collection", name)
	}
	return nil
}

func (ref reference) verify(data []byte) error {
	if ref.Length != nil && *ref.Length != len(data) {
		return fmt.Errorf("length %d does not match expected length %d", len(data), *ref.Length)
	}
	for algorithm, want := range ref.Hashes {
		var got string
		switch algorithm {
		case "sha256":
			sum := sha256.Sum256(data)
			got = hex.EncodeToString(sum[:])
		case "sha512":
			sum := sha512.Sum512(data)
			got = hex.EncodeToString(sum[:])
		default:
			continue
		}
		if got != want {
			return fmt.Errorf("%s digest does not match published metadata", algorithm)
		}
	}
	return nil
}

func readCertificates(ctx context.Context, readFile readRepositoryFile, targets metadata, consistent bool, now time.Time) (map[certificate]time.Time, error) {
	ref, ok := targets.Targets[trustedRoot]
	if !ok {
		// An initialized repository can have no Sigstore targets yet.
		return nil, nil
	}
	name := trustedRoot
	if consistent {
		digest := ref.Hashes["sha256"]
		size := sha256.Size
		if digest == "" {
			digest = ref.Hashes["sha512"]
			size = sha512.Size
		}
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != size {
			return nil, fmt.Errorf("%s has no valid SHA-256 or SHA-512 digest", trustedRoot)
		}
		name = digest + "." + name
	}
	data, err := readFile(ctx, path.Join("targets", name))
	if err != nil {
		return nil, fmt.Errorf("read published %s: %w", trustedRoot, err)
	}
	if err := ref.verify(data); err != nil {
		return nil, fmt.Errorf("check published %s: %w", trustedRoot, err)
	}
	var bundle struct {
		Fulcio []authority `json:"certificateAuthorities"`
		TSA    []authority `json:"timestampAuthorities"`
	}
	if err := json.Unmarshal(data, &bundle); err != nil {
		return nil, fmt.Errorf("decode %s: %w", trustedRoot, err)
	}
	certs := make(map[certificate]time.Time)
	fulcioErr := collectCertificates(certs, "fulcio", bundle.Fulcio, now)
	tsaErr := collectCertificates(certs, "tsa", bundle.TSA, now)
	return certs, errors.Join(fulcioErr, tsaErr)
}

func collectCertificates(certs map[certificate]time.Time, component string, authorities []authority, now time.Time) error {
	var failures []error
	for index, ca := range authorities {
		if now.Before(ca.ValidFor.Start) || (!ca.ValidFor.End.IsZero() && !now.Before(ca.ValidFor.End)) {
			continue
		}
		if len(ca.CertChain.Certificates) == 0 {
			failures = append(failures, fmt.Errorf("%s authority %d has an empty certificate chain", component, index))
		}
		for _, raw := range ca.CertChain.Certificates {
			parsed, err := parsePublishedCertificates(raw.RawBytes)
			if err != nil {
				failures = append(failures, fmt.Errorf("decode %s authority %d certificate: %w", component, index, err))
			}
			for _, cert := range parsed {
				sum := sha256.Sum256(cert.Raw)
				certs[certificate{component, hex.EncodeToString(sum[:]), cert.Subject.CommonName}] = cert.NotAfter
			}
		}
	}
	return errors.Join(failures...)
}

// parsePublishedCertificates accepts canonical DER and the PEM chains found in
// legacy published trust bundles. Valid certificates are returned with any parse errors.
func parsePublishedCertificates(data []byte) ([]*x509.Certificate, error) {
	const beginPEM = "-----BEGIN "
	remaining := bytes.TrimSpace(data)
	if !bytes.HasPrefix(remaining, []byte(beginPEM)) {
		cert, err := x509.ParseCertificate(data)
		if err != nil {
			return nil, err
		}
		return []*x509.Certificate{cert}, nil
	}

	var certificates []*x509.Certificate
	var failures []error
	for len(remaining) > 0 {
		block, rest := pem.Decode(remaining)
		if block == nil {
			failures = append(failures, errors.New("invalid certificate PEM data"))
			break
		}
		// pem.Decode can skip malformed blocks while looking for a valid one.
		consumed := remaining[:len(remaining)-len(rest)]
		if !bytes.HasPrefix(consumed, []byte(beginPEM)) || bytes.Contains(consumed, []byte("\n"+beginPEM)) {
			failures = append(failures, errors.New("skipped malformed certificate PEM data"))
		}
		remaining = bytes.TrimSpace(rest)
		if block.Type != "CERTIFICATE" {
			failures = append(failures, fmt.Errorf("unexpected PEM block %q in certificate chain", block.Type))
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		certificates = append(certificates, cert)
	}
	return certificates, errors.Join(failures...)
}
