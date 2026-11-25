package trustroot

import (
	"fmt"

	rhtasv1 "github.com/securesign/operator/api/v1"
)

// ErrorResolveServiceUrl is returned when a legacy init/migration path cannot
// resolve a component service URL.
var ErrorResolveServiceUrl = fmt.Errorf("failed to resolve service url")

// FirstBinding returns the first binding in the list, or an empty TrustRootBinding
// when the list is empty.
func FirstBinding[T TrustRootBinder](bindings []T) TrustRootBinder {
	if len(bindings) == 0 {
		return rhtasv1.TrustRootBinding{}
	}
	return bindings[0]
}
