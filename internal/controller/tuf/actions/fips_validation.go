package actions

import (
	"context"
	"fmt"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/internal/action"
	fipsAction "github.com/securesign/operator/internal/action/fips"
	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/controller/tuf/trustroot"
	fipsutil "github.com/securesign/operator/internal/utils/fips"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func NewFIPSValidationAction() action.Action[*rhtasv1.Tuf] {
	return fipsAction.NewAction(
		fipsutil.FIPSCondition,
		tufConstants.ComponentName,
		fipsAction.Wrapper(fipsAction.Config[*rhtasv1.Tuf]{
			CryptoMaterial: tufCryptoMaterial,
		}),
	)
}

func tufCryptoMaterial(ctx context.Context, i *rhtasv1.Tuf, c client.Client) ([]fipsAction.CryptoRef, error) {
	var refs []fipsAction.CryptoRef

	components := map[string][]rhtasv1.TrustRootBinding{
		"ctlog":  i.Status.TrustRoot.Published.Ctlog,
		"fulcio": trustroot.AsTrustRootBindings(i.Status.TrustRoot.Published.Fulcio),
		"rekor":  i.Status.TrustRoot.Published.Rekor,
		"tsa":    i.Status.TrustRoot.Published.Tsa,
	}
	for component, array := range components {
		for _, key := range array {

			if key.SecretRef == nil {
				continue
			}
			if err := fipsAction.AppendSecretRef(ctx, c, i.Namespace, key.SecretRef,
				fmt.Sprintf("status.trustRoot.published.%s[0].secretRef", component), fipsutil.ValidateCryptoMaterialPEM, &refs); err != nil {
				return nil, err
			}
		}
	}

	return refs, nil
}
