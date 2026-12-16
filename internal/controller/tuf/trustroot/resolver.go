// Package trustroot resolves configured component bindings for TUF publication.
package trustroot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action/trustmaterial"
	"github.com/securesign/operator/internal/apis"
	"github.com/securesign/operator/internal/constants"
	ctlogutils "github.com/securesign/operator/internal/controller/ctlog/utils"
	tufconstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/serviceresolver"
	k8sutils "github.com/securesign/operator/internal/utils/kubernetes"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	ErrResolveBinding = errors.New("failed to resolve component binding")
)

var componentSuppliers = map[ComponentKey]func() apis.AddressableConditionAware{
	Rekor:  func() apis.AddressableConditionAware { return &rhtasv1.Rekor{} },
	CTFE:   func() apis.AddressableConditionAware { return &rhtasv1.CTlog{} },
	Fulcio: func() apis.AddressableConditionAware { return &rhtasv1.Fulcio{} },
	TSA:    func() apis.AddressableConditionAware { return &rhtasv1.TimestampAuthority{} },
}

var materialFromStatus = map[reflect.Type]func(apis.AddressableConditionAware) string{
	reflect.TypeOf(&rhtasv1.Rekor{}): func(obj apis.AddressableConditionAware) string { return obj.(*rhtasv1.Rekor).Status.PublicKey },
	reflect.TypeOf(&rhtasv1.CTlog{}): func(obj apis.AddressableConditionAware) string {
		ctlog := obj.(*rhtasv1.CTlog)
		activeLog := ctlogutils.ActiveLogStatus(ctlog.Status.Logs)
		if activeLog != nil {
			return activeLog.PublicKey
		}
		return ""
	},
	reflect.TypeOf(&rhtasv1.Fulcio{}): func(obj apis.AddressableConditionAware) string { return obj.(*rhtasv1.Fulcio).Status.CertificateChain },
	reflect.TypeOf(&rhtasv1.TimestampAuthority{}): func(obj apis.AddressableConditionAware) string {
		return obj.(*rhtasv1.TimestampAuthority).Status.CertificateChain
	},
}

// ResolveBinding resolves the address and trust material for a component binding.
func ResolveBinding(ctx context.Context, cli client.Client, namespace string, component ComponentKey, b TrustRootBinder) (ResolvedBinding, error) {
	if IsNameOnlyBinding(b) {
		return ResolvedBinding{}, nil
	}
	if err := validateExplicitBinding(b); err != nil {
		return ResolvedBinding{}, err
	}
	componentInstanceSupplier, ok := componentSuppliers[component]
	if !ok {
		return ResolvedBinding{}, fmt.Errorf("no component supplier found for %q", component)
	}
	componentInstance := componentInstanceSupplier()

	address, err := serviceresolver.ResolveExternalServiceUrl(ctx, cli, b.GetServiceRef(), namespace, componentInstance)
	if err != nil {
		return ResolvedBinding{}, fmt.Errorf("%w: %w", ErrResolveBinding, err)
	}

	material, err := resolveMaterial(ctx, cli, namespace, b, componentInstance)
	if err != nil {
		return ResolvedBinding{}, err
	}

	resolved := ResolvedBinding{
		BaseURL:       address,
		TrustMaterial: string(material),
	}
	if validFor := b.GetValidFor(); validFor != nil {
		resolved.ValidFor = ResolvedValidity{
			Start: validFor.Start.DeepCopy(),
			End:   validFor.End.DeepCopy(),
		}
	}

	if component == Fulcio {
		issuers, err := ResolveOIDCIssuers(ctx, cli, namespace, b, componentInstance)
		if err != nil {
			return ResolvedBinding{}, err
		}
		resolved.OIDCIssuers = issuers
	}

	return resolved, nil
}

// ResolveOIDCIssuers returns explicit issuers from the binding when set, otherwise
// loads them from the referenced Fulcio CR.
func ResolveOIDCIssuers(
	ctx context.Context,
	cli client.Client,
	namespace string,
	b TrustRootBinder,
	componentInstance apis.AddressableConditionAware,
) ([]string, error) {
	if src, ok := b.(oidcIssuerBinder); ok {
		if issuers := src.GetOIDCIssuers(); len(issuers) > 0 {
			return append([]string(nil), issuers...), nil
		}
	}

	fulcio, ok := componentInstance.(*rhtasv1.Fulcio)
	if !ok {
		return nil, nil
	}
	if err := ensureFetched(ctx, cli, namespace, b.GetServiceRef(), fulcio); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrResolveBinding, err)
	}

	out := make([]string, 0, len(fulcio.Spec.Config.OIDCIssuers))
	for _, oidc := range fulcio.Spec.Config.OIDCIssuers {
		if issuer := cmp.Or(oidc.IssuerURL, oidc.Issuer); issuer != "" {
			out = append(out, issuer)
		}
	}
	return out, nil
}

func resolveMaterial(ctx context.Context, cli client.Client, namespace string, b TrustRootBinder, componentInstance apis.AddressableConditionAware) ([]byte, error) {
	if b.GetSecretRef() != nil {
		data, err := k8sutils.GetSecretData(ctx, cli, namespace, b.GetSecretRef())
		if err != nil {
			return nil, fmt.Errorf("fail to load secret %s: %w", b.GetSecretRef().Name, err)
		}
		if err := trustmaterial.ValidatePEM(data); err != nil {
			return nil, fmt.Errorf("trust material is not valid PEM: %w", err)
		}
		return data, nil
	}

	if err := ensureFetched(ctx, cli, namespace, b.GetServiceRef(), componentInstance); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrResolveBinding, err)
	}
	if !meta.IsStatusConditionTrue(componentInstance.GetConditions(), constants.ReadyCondition) {
		return nil, fmt.Errorf("%w: %T %s not ready", ErrResolveBinding, componentInstance, componentInstance.GetName())
	}

	materialFromStatus, ok := materialFromStatus[reflect.TypeOf(componentInstance)]
	if !ok {
		return nil, fmt.Errorf("can't resolve trust material from status for %T", componentInstance)
	}

	material := []byte(materialFromStatus(componentInstance))
	if err := trustmaterial.ValidatePEM(material); err != nil {
		return nil, fmt.Errorf("trust material is not valid PEM: %w", err)
	}
	return material, nil
}

// ensureFetched populates instance via ref-or-autoload if it hasn't already been
// populated.
func ensureFetched(ctx context.Context, cli client.Client, namespace string, ref rhtasv1.ServiceReference, instance client.Object) error {
	if instance.GetName() != "" {
		return nil
	}
	return serviceresolver.PopulateInstance(ctx, cli, ref, namespace, instance)
}

// Resolve resolves the configured component bindings into a trust root document.
func Resolve(ctx context.Context, cli client.Client, namespace string, source rhtasv1.TrustRootSnapshot) (ResolvedTrustRootDocument, error) {
	var components ResolvedComponents
	var err error
	if components.Rekor, err = resolveBindings(ctx, cli, namespace, Rekor, source.Rekor); err != nil {
		return ResolvedTrustRootDocument{}, err
	}
	if components.Ctlog, err = resolveBindings(ctx, cli, namespace, CTFE, source.Ctlog); err != nil {
		return ResolvedTrustRootDocument{}, err
	}
	if components.Fulcio, err = resolveBindings(ctx, cli, namespace, Fulcio, source.Fulcio); err != nil {
		return ResolvedTrustRootDocument{}, err
	}
	if components.Tsa, err = resolveBindings(ctx, cli, namespace, TSA, source.Tsa); err != nil {
		return ResolvedTrustRootDocument{}, err
	}
	return ResolvedTrustRootDocument{ApiVersion: tufconstants.TufCliApiVersion, Components: components}, nil
}

func resolveBindings[T TrustRootBinder](ctx context.Context, cli client.Client, namespace string, component ComponentKey, bindings []T) (map[string]ResolvedBinding, error) {
	resolved := make(map[string]ResolvedBinding, len(bindings))
	for i, binding := range bindings {
		if _, exists := resolved[binding.GetName()]; exists {
			return nil, fmt.Errorf("duplicate TUF target %q for %s", binding.GetName(), component)
		}

		entry, err := ResolveBinding(ctx, cli, namespace, component, binding)
		if err != nil {
			return nil, fmt.Errorf("resolve %s binding %d: %w", component, i, err)
		}
		resolved[binding.GetName()] = entry
	}
	return resolved, nil
}

// IsNameOnlyBinding reports whether the binding only names an existing target.
func IsNameOnlyBinding(b TrustRootBinder) bool {
	ref := b.GetServiceRef()
	if b.GetName() == "" || ref.Ref != nil || ref.URL != "" || b.GetSecretRef() != nil || b.GetValidFor() != nil {
		return false
	}
	fulcio, ok := b.(oidcIssuerBinder)
	return !ok || len(fulcio.GetOIDCIssuers()) == 0
}

func validateExplicitBinding(b TrustRootBinder) error {
	serviceRef := b.GetServiceRef()
	if hasServiceRef(serviceRef.Ref) {
		return nil
	}

	address, err := url.Parse(serviceRef.URL)
	switch {
	case err != nil:
		return fmt.Errorf("invalid URL: %w", err)
	case address.Hostname() == "":
		return fmt.Errorf("binding requires ref or a URL with a hostname")
	case b.GetSecretRef() == nil:
		return fmt.Errorf("binding requires ref or secretRef")
	default:
		return nil
	}
}

func hasServiceRef(ref *rhtasv1.ServiceReferenceRef) bool {
	return ref != nil && ref.Name != ""
}

func MaterializeBinding(b *rhtasv1.TrustRootBinding, ref *rhtasv1.SecretKeySelector, resolved ResolvedBinding) {
	b.SecretRef = ref
	b.Ref = nil
	b.URL = resolved.BaseURL
	if resolved.ValidFor.Start != nil || resolved.ValidFor.End != nil {
		b.ValidFor = &rhtasv1.ValidFor{
			Start: resolved.ValidFor.Start.DeepCopy(),
			End:   resolved.ValidFor.End.DeepCopy(),
		}
	}
}

func MaterializeBindingWithOidcIssuers(b *rhtasv1.TrustRootBindingWithOIDC, ref *rhtasv1.SecretKeySelector, resolved ResolvedBinding) {
	MaterializeBinding(&b.TrustRootBinding, ref, resolved)
	b.OIDCIssuers = resolved.OIDCIssuers
}
