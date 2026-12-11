package trustrootsync

import (
	"encoding/json"
	"errors"
	"testing"

	. "github.com/onsi/gomega"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	"gomodules.xyz/jsonpatch/v2"
)

func TestCreateJSONPatch_AtomicArrays(t *testing.T) {
	t.Parallel()

	const target = "fulcio~test.pem"
	const targetPath = "/components/fulcio/fulcio~0test.pem"
	document := func(uri string, issuers []string) trustroot.ResolvedTrustRootDocument {
		return trustroot.ResolvedTrustRootDocument{
			ApiVersion: tufConstants.TufCliApiVersion,
			Components: trustroot.ResolvedComponents{
				Fulcio: map[string]trustroot.ResolvedBinding{
					target: {BaseURL: uri, OIDCIssuers: issuers},
				},
			},
		}
	}

	for name, tt := range map[string]struct {
		before []string
		after  []string
	}{
		"replace and remove issuers": {
			before: []string{"https://old.example.com", "https://removed.example.com"},
			after:  []string{"https://new.example.com"},
		},
		"append an issuer": {
			before: []string{"https://old.example.com"},
			after:  []string{"https://old.example.com", "https://new.example.com"},
		},
		"add the first issuer": {
			before: []string{},
			after:  []string{"https://new.example.com"},
		},
		"clear all issuers": {
			before: []string{"https://old.example.com"},
			after:  []string{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			actual := document("https://old-fulcio.example.com", tt.before)
			desired := document("https://new-fulcio.example.com", tt.after)

			patch, err := createJSONPatch(actual, desired, setAPIVersion(tufConstants.TufCliApiVersion), atomicArrays())
			g.Expect(err).To(Succeed())
			g.Expect(validatePatch(patch)).To(Succeed())
			g.Expect(patch[0]).To(Equal(jsonpatch.NewOperation("test", "/apiVersion", tufConstants.TufCliApiVersion)))
			g.Expect(patch[1:]).To(ConsistOf(
				jsonpatch.NewOperation("replace", targetPath+"/oidcIssuers", tt.after),
				jsonpatch.NewOperation("replace", targetPath+"/uri", "https://new-fulcio.example.com"),
			))

			encoded, err := json.Marshal(patch)
			g.Expect(err).To(Succeed())
			applied, err := applyPatch(actual, string(encoded))
			g.Expect(err).To(Succeed())
			g.Expect(applied).To(Equal(&desired))

			replayed, err := applyPatch(*applied, string(encoded))
			g.Expect(err).To(Succeed())
			g.Expect(replayed).To(Equal(&desired))
		})
	}
}

func TestCreateJSONPatch_OptionError(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)
	optionErr := errors.New("patch option failed")
	option := func(_, _ trustroot.ResolvedTrustRootDocument, _ *[]jsonpatch.Operation) error {
		return optionErr
	}

	patch, err := createJSONPatch(trustroot.ResolvedTrustRootDocument{}, trustroot.ResolvedTrustRootDocument{}, option)
	g.Expect(err).To(MatchError(optionErr))
	g.Expect(patch).To(BeNil())
}

func TestCreateJSONPatch_OmitsAddsForNameOnlyBindings(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)

	actual := trustroot.ResolvedTrustRootDocument{
		ApiVersion: tufConstants.TufCliApiVersion,
		Components: trustroot.ResolvedComponents{
			Rekor: map[string]trustroot.ResolvedBinding{},
		},
	}
	binding := trustroot.ResolvedBinding{
		BaseURL:       "https://rekor.example.com",
		TrustMaterial: "new key",
	}
	desired := actual
	desired.Components.Rekor = map[string]trustroot.ResolvedBinding{
		"name-only.pub": {},
		"rekor.pub":     binding,
	}

	patch, err := createJSONPatch(actual, desired, noEmptyAddOps())
	g.Expect(err).To(Succeed())
	g.Expect(patch).To(HaveLen(1))
	g.Expect(patch[0].Operation).To(Equal("add"))
	g.Expect(patch[0].Path).To(Equal("/components/rekor/rekor.pub"))
}

func TestValidatePatch_RejectsInvalidOperations(t *testing.T) {
	t.Parallel()

	const target = "/components/rekor/rekor.pub"
	version := jsonpatch.NewOperation("test", "/apiVersion", tufConstants.TufCliApiVersion)
	replaceURI := jsonpatch.NewOperation("replace", target+"/uri", "https://rekor.example.com")

	for name, tt := range map[string]struct {
		patch     []jsonpatch.Operation
		wantError string
	}{
		"version test alone": {
			patch:     []jsonpatch.Operation{version},
			wantError: "patch must have at least 2 operations",
		},
		"missing initial version test": {
			patch:     []jsonpatch.Operation{replaceURI, version},
			wantError: "first operation must be apiVersion test",
		},
		"replace target": {
			patch:     []jsonpatch.Operation{version, jsonpatch.NewOperation("replace", target, trustroot.ResolvedBinding{})},
			wantError: "replace operations are supported only on the component level",
		},
		"replace trust material": {
			patch:     []jsonpatch.Operation{version, jsonpatch.NewOperation("replace", target+"/material", "new key")},
			wantError: "replace operation is not allowed on material path",
		},
		"add target field": {
			patch:     []jsonpatch.Operation{version, jsonpatch.NewOperation("add", target+"/uri", "https://rekor.example.com")},
			wantError: "add operations are supported only on the component level",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			g.Expect(validatePatch(tt.patch)).To(MatchError(ContainSubstring(tt.wantError)))
		})
	}
}

func TestApplyPatch_RejectsInvalidPatches(t *testing.T) {
	t.Parallel()

	actual := trustroot.ResolvedTrustRootDocument{ApiVersion: tufConstants.TufCliApiVersion}
	for name, patch := range map[string]string{
		"malformed JSON": `[`,
		"wrong version":  `[{"op":"test","path":"/apiVersion","value":"rhtas.tufcli/v2"}]`,
		"invalid result": `[{"op":"replace","path":"/apiVersion","value":42}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)
			result, err := applyPatch(actual, patch)
			g.Expect(err).To(HaveOccurred())
			g.Expect(result).To(BeNil())
		})
	}
}
