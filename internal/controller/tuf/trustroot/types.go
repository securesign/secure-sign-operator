package trustroot

import (
	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/apis"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ComponentKey identifies a trust root component by its well-known TUF target filename.
type ComponentKey string

const (
	Rekor  ComponentKey = ComponentKey(rhtasv1.TufKeyRekor)
	CTFE   ComponentKey = ComponentKey(rhtasv1.TufKeyCTFE)
	Fulcio ComponentKey = ComponentKey(rhtasv1.TufKeyFulcio)
	TSA    ComponentKey = ComponentKey(rhtasv1.TufKeyTSA)
)

// TrustRootBinder is implemented by Spec/status bindings that can be resolved
// into a TUF trust-root target.
type TrustRootBinder interface {
	apis.ServiceReferencer
	GetSecretRef() *rhtasv1.SecretKeySelector
	GetValidFor() *rhtasv1.ValidFor
	GetName() string
}

// oidcIssuerBinder is implemented by Fulcio bindings that may carry explicit OIDC issuers.
type oidcIssuerBinder interface {
	GetOIDCIssuers() []string
}

// ResolvedBinding holds the publication inputs for a TUF target.
type ResolvedBinding struct {
	BaseURL       string           `json:"uri"`
	TrustMaterial string           `json:"material"`
	ValidFor      ResolvedValidity `json:"validFor"`
	OIDCIssuers   []string         `json:"oidcIssuers,omitzero"`
}

// ResolvedValidity holds the optional bounds of a target's validity interval.
type ResolvedValidity struct {
	Start *metav1.Time `json:"start"`
	End   *metav1.Time `json:"end"`
}

// ResolvedComponents holds the resolved bindings indexed by TUF target filename.
type ResolvedComponents struct {
	Ctlog  map[string]ResolvedBinding `json:"ctlog"`
	Fulcio map[string]ResolvedBinding `json:"fulcio"`
	Rekor  map[string]ResolvedBinding `json:"rekor"`
	Tsa    map[string]ResolvedBinding `json:"tsa"`
}

// ResolvedTrustRootDocument holds the resolved component maps used to generate a trust root patch.
type ResolvedTrustRootDocument struct {
	ApiVersion string             `json:"apiVersion,omitempty"`
	Components ResolvedComponents `json:"components"`
}
