package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/securesign/operator/internal/annotations"
	"github.com/securesign/operator/internal/config"
	apiErrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sLabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/util/csaupgrade"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	configv1 "github.com/openshift/api/config/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	FieldManager             = "securesign-operator"
	inContainerNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
	kubeConfigEnvVar         = "KUBECONFIG"

	// LegacyFieldManager is the field manager the pre-SSA reconciler
	// (controllerutil.CreateOrUpdate, an Update operation) left on objects
	// already running on clusters. The API server derived it from the binary's
	// User-Agent, i.e. the operator binary name "manager" (see the "-o manager"
	// build and ENTRYPOINT ["/manager"] in the Dockerfiles). Its lingering
	// Update ownership co-owns the fields we manage, which blocks SSA from
	// pruning fields we stop declaring.
	LegacyFieldManager = "manager"
)

type ManagedClient struct {
	client.Client
	manager string
}

func (c *ManagedClient) GetManager() string {
	return c.manager
}

func WithFieldManager(c client.Client, manager string) client.Client {
	return &ManagedClient{
		Client:  client.WithFieldOwner(c, manager),
		manager: manager,
	}
}

func getDefaultKubeConfigFile() (string, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, ".kube", "config"), nil
}

func ContainerMode() (bool, error) {
	// When kube config is set, container mode is not used
	if os.Getenv(kubeConfigEnvVar) != "" {
		return false, nil
	}
	// Use container mode only when the kubeConfigFile does not exist and the container namespace file is present
	configFile, err := getDefaultKubeConfigFile()
	if err != nil {
		return false, err
	}
	configFilePresent := true
	_, err = os.Stat(configFile)
	if err != nil && os.IsNotExist(err) {
		configFilePresent = false
	} else if err != nil {
		return false, err
	}
	if !configFilePresent {
		_, err := os.Stat(inContainerNamespaceFile)
		if os.IsNotExist(err) {
			return false, nil
		}
		return true, err
	}
	return false, nil
}

func IsOpenShift() bool {
	return config.Openshift
}

func CalculateHostname(ctx context.Context, client client.Client, svcName, ns string) (string, error) {
	if IsOpenShift() {
		ingress := &configv1.Ingress{}
		if err := client.Get(ctx, types.NamespacedName{Name: "cluster"}, ingress); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s-%s.%s", svcName, ns, ingress.Spec.Domain), nil
	}
	return fmt.Sprintf(config.IngressHostTemplate, svcName, ns), nil
}

func FindByLabelSelector(ctx context.Context, c client.Client, list client.ObjectList, namespace, labelSelector string) error {
	selector, err := k8sLabels.Parse(labelSelector)
	listOptions := &client.ListOptions{
		LabelSelector: selector,
	}
	if err != nil {
		return err
	}

	return c.List(ctx, list, client.InNamespace(namespace), listOptions)
}

// Create posts an apply configuration as a new object and returns the server response.
func Create(ctx context.Context, cli client.Client, configuration runtime.ApplyConfiguration) (*unstructured.Unstructured, error) {
	if configuration == nil {
		return nil, errors.New("apply configuration is required")
	}
	fields, err := runtime.DefaultUnstructuredConverter.ToUnstructured(configuration)
	if err != nil {
		return nil, fmt.Errorf("could not convert apply configuration for create: %w", err)
	}
	obj := &unstructured.Unstructured{Object: fields}
	if err := cli.Create(ctx, obj); err != nil {
		return nil, err
	}
	return obj, nil
}

// migrateApplyManagedFields transfers the operator's Update ownership to its Apply
// manager so it can also prune fields it stops declaring.
func migrateApplyManagedFields(ctx context.Context, cli client.Client, live client.Object, includeCreateManager bool) error {
	withManager, ok := cli.(*ManagedClient)
	if !ok {
		return fmt.Errorf("client manager cannot be found for %T", cli)
	}
	updaters := sets.New(LegacyFieldManager)
	if includeCreateManager {
		updaters.Insert(withManager.manager)
	}
	patch, err := csaupgrade.UpgradeManagedFieldsPatch(live, updaters, withManager.manager)
	if err != nil {
		return fmt.Errorf("computing managed-fields upgrade patch: %w", err)
	}
	if patch == nil {
		return nil
	}
	if err := cli.Patch(ctx, live, client.RawPatch(types.JSONPatchType, patch)); err != nil {
		return fmt.Errorf("applying managed-fields upgrade patch: %w", err)
	}
	return nil
}

// Apply performs a Server-Side Apply for named, idempotent resources using typed
// apply configurations. It checks the pause annotation, migrates legacy field
// ownership, and returns true when the object was created or changed.
//
// For one-shot GenerateName resources (Jobs, config Secrets) use Create instead.
func Apply(ctx context.Context, cli client.Client, obj runtime.ApplyConfiguration, live client.Object) (bool, error) {
	key := client.ObjectKeyFromObject(live)

	resourceVersion := ""
	if err := cli.Get(ctx, key, live); err != nil {
		if !apiErrors.IsNotFound(err) {
			return false, err
		}
	} else {
		annoStr, found := live.GetAnnotations()[annotations.PausedReconciliation]
		if found {
			if paused, _ := strconv.ParseBool(annoStr); paused {
				return false, nil
			}
		}
		if err := migrateApplyManagedFields(ctx, cli, live, false); err != nil {
			return false, err
		}
		resourceVersion = live.GetResourceVersion()
	}

	if err := cli.Apply(ctx, obj, client.ForceOwnership); err != nil {
		return false, err
	}

	// Re-read to get the post-apply resourceVersion for change detection.
	result, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return false, err
	}

	appliedVersion, found, err := unstructured.NestedString(
		result, "metadata", "resourceVersion",
	)
	if err != nil || !found {
		return false, fmt.Errorf("resourceVersion missing from apply response")
	}

	return appliedVersion != resourceVersion, nil
}

// ApplyOwned creates a named object or updates one controlled by owner. Pass an
// uncached reader so caller-created objects are visible even without operator labels.
func ApplyOwned(ctx context.Context, cli client.Client, reader client.Reader, owner, live client.Object, desired runtime.ApplyConfiguration) error {
	key := client.ObjectKeyFromObject(live)
	if err := reader.Get(ctx, key, live); err != nil {
		if apiErrors.IsNotFound(err) {
			// A concurrent create yields AlreadyExists, so it cannot lead to adoption.
			_, err := Create(ctx, cli, desired)
			return err
		}
		return err
	}

	if !metav1.IsControlledBy(live, owner) {
		return fmt.Errorf("%s already exists without the expected controller owner", key)
	}
	if paused, _ := strconv.ParseBool(live.GetAnnotations()[annotations.PausedReconciliation]); paused {
		return nil
	}
	if err := migrateApplyManagedFields(ctx, cli, live, true); err != nil {
		return err
	}

	fields, err := runtime.DefaultUnstructuredConverter.ToUnstructured(desired)
	if err != nil {
		return fmt.Errorf("convert apply configuration: %w", err)
	}
	object := &unstructured.Unstructured{Object: fields}
	// Tie the apply to the checked object and version. The UID also prevents
	// server-side apply from recreating an object deleted after the read.
	object.SetUID(live.GetUID())
	object.SetResourceVersion(live.GetResourceVersion())
	return cli.Apply(ctx, client.ApplyConfigurationFromUnstructured(object), client.ForceOwnership)
}

func CreateOrUpdate[T client.Object](ctx context.Context, cli client.Client, obj T, fn ...func(object T) error) (result controllerutil.OperationResult, err error) {
	err = retry.OnError(retry.DefaultRetry, func(err error) bool {
		return apiErrors.IsConflict(err) || apiErrors.IsAlreadyExists(err)
	}, func() error {
		var createUpdateError error
		result, createUpdateError = controllerutil.CreateOrUpdate(ctx, cli, obj, func() (fnError error) {
			annoStr, find := obj.GetAnnotations()[annotations.PausedReconciliation]
			if find {
				annoBool, _ := strconv.ParseBool(annoStr)
				if annoBool {
					return
				}
			}
			for _, f := range fn {
				fnError = errors.Join(fnError, f(obj))
			}
			return
		})
		return createUpdateError
	})
	return
}
