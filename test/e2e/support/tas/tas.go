package tas

import (
	"context"
	"strings"

	. "github.com/onsi/gomega"
	"github.com/securesign/operator/test/e2e/support/tas/cosign"
	"github.com/securesign/operator/test/e2e/support/tas/securesign"
	"github.com/securesign/operator/test/e2e/support/tas/tsa"

	rhtasv1 "github.com/securesign/operator/api/v1"
	"github.com/securesign/operator/test/e2e/support/tas/ctlog"
	"github.com/securesign/operator/test/e2e/support/tas/fulcio"
	"github.com/securesign/operator/test/e2e/support/tas/rekor"
	"github.com/securesign/operator/test/e2e/support/tas/trillian"
	"github.com/securesign/operator/test/e2e/support/tas/tuf"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	runtimeCli "sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	kinds = []string{
		"Securesign",
		"Trillian",
		"Fulcio",
		"Rekor",
		"CTlog",
		"Tuf",
		"TimestampAuthority",
	}
	gv = rhtasv1.GroupVersion
)

func waitForCRD(cli runtimeCli.Client, gv schema.GroupVersion, kind string) {
	Eventually(func() error {
		mapper := cli.RESTMapper()

		_, err := mapper.RESTMapping(schema.GroupKind{Group: gv.Group, Kind: kind}, gv.Version)
		if err != nil {
			// We must invalidate the cache so the next tick actually queries the API server.
			meta.MaybeResetRESTMapper(mapper)
			return err
		}

		return nil
	}).Should(Succeed(), "Timed out waiting for RESTMapping of %s", kind)
}

func VerifyCRDRESTEndpoints(ctx context.Context, cli runtimeCli.Client) {
	VerifyCRDRESTEndpointsForVersion(ctx, cli, gv)
}

func VerifyCRDRESTEndpointsForVersion(ctx context.Context, cli runtimeCli.Client, version schema.GroupVersion) {
	for _, kind := range kinds {
		waitForCRD(cli, version, kind)
	}
}

func VerifyAllComponents(ctx context.Context, cli runtimeCli.Client, s *rhtasv1.Securesign, trillianDBPresent bool, rekorRedisPresent bool) {
	trillian.Verify(ctx, cli, s.Namespace, s.Name, trillianDBPresent)
	fulcio.Verify(ctx, cli, s.Namespace, s.Name)
	tsa.Verify(ctx, cli, s.Namespace, s.Name)
	rekor.Verify(ctx, cli, s.Namespace, s.Name, rekorRedisPresent)
	ctlog.Verify(ctx, cli, s.Namespace, s.Name)
	tuf.Verify(ctx, cli, s.Namespace, s.Name)
	securesign.Verify(ctx, cli, s.Namespace, s.Name)
}

func withPathAndCABundle(path string) OmegaMatcher {
	hasPath := WithTransform(func(c admissionregistrationv1.WebhookClientConfig) string {
		return *c.Service.Path
	}, Equal(path))
	hasCABundle := WithTransform(func(c admissionregistrationv1.WebhookClientConfig) []byte {
		return c.CABundle
	}, Not(BeEmpty()))
	return And(hasPath, hasCABundle)
}

// rhtasWebhook returns the client config of an RHTAS admission webhook, or nil.
func rhtasWebhook(c admissionregistrationv1.WebhookClientConfig) *admissionregistrationv1.WebhookClientConfig {
	if c.Service == nil || c.Service.Path == nil {
		return nil
	}
	if strings.HasPrefix(*c.Service.Path, "/mutate-rhtas-redhat-com-") || strings.HasPrefix(*c.Service.Path, "/validate-rhtas-redhat-com-") {
		return &c
	}
	return nil
}

func VerifyWebhook(ctx context.Context, cli runtimeCli.Client) {
	kinds := []string{"ctlog", "fulcio", "rekor", "securesign", "timestampauthority", "trillian", "tuf"}
	expected := make([]any, 0, 2*len(kinds))
	for _, k := range kinds {
		expected = append(expected,
			withPathAndCABundle("/mutate-rhtas-redhat-com-v1-"+k),
			withPathAndCABundle("/validate-rhtas-redhat-com-v1-"+k))
	}

	Eventually(func(g Gomega) {
		// Kustomize creates a single configuration per type with all webhooks;
		// OLM creates a separate configuration per webhook definition.
		var all []admissionregistrationv1.WebhookClientConfig

		mwcList := &admissionregistrationv1.MutatingWebhookConfigurationList{}
		g.Expect(cli.List(ctx, mwcList)).To(Succeed())
		for _, mwc := range mwcList.Items {
			for _, w := range mwc.Webhooks {
				if c := rhtasWebhook(w.ClientConfig); c != nil {
					all = append(all, *c)
				}
			}
		}

		vwcList := &admissionregistrationv1.ValidatingWebhookConfigurationList{}
		g.Expect(cli.List(ctx, vwcList)).To(Succeed())
		for _, vwc := range vwcList.Items {
			for _, w := range vwc.Webhooks {
				if c := rhtasWebhook(w.ClientConfig); c != nil {
					all = append(all, *c)
				}
			}
		}

		g.Expect(all).To(ContainElements(expected...))
	}).Should(Succeed())
}

func VerifyByCosign(ctx context.Context, targetImageName string, tufUrl, fulcioUrl, rekorUrl, tsaUrl string) {
	// use local cosign as default option
	cosign.NewLocalCosign(tufUrl, fulcioUrl, rekorUrl, tsaUrl).VerifyByCosign(ctx, targetImageName)
}
