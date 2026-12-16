package trustroot

import (
	"fmt"
	"slices"

	rhtasv1 "github.com/securesign/operator/api/v1"
)

// ErrorResolveServiceUrl is returned when a legacy init/migration path cannot
// resolve a component service URL.
var ErrorResolveServiceUrl = fmt.Errorf("failed to resolve service url")

// FindLegacyBinding matches the legacy target name or falls back to a single
// unnamed binding. With no match, it returns the zero value and false.
func FindLegacyBinding[T TrustRootBinder](bindings []T, key string) (T, bool) {
	index := slices.IndexFunc(bindings, func(t T) bool {
		return t.GetName() == key
	})
	if index >= 0 {
		return bindings[index], true
	}
	if len(bindings) == 1 && bindings[0].GetName() == "" {
		return bindings[0], true
	}
	var absent T
	return absent, false
}

// AsTrustRootBindings returns shallow copies of the embedded bindings in order.
func AsTrustRootBindings(bindings []rhtasv1.TrustRootBindingWithOIDC) []rhtasv1.TrustRootBinding {
	result := make([]rhtasv1.TrustRootBinding, len(bindings))
	for i, binding := range bindings {
		result[i] = binding.TrustRootBinding
	}
	return result
}
