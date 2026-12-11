package trustrootsync

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	tufConstants "github.com/securesign/operator/internal/controller/tuf/constants"
	"github.com/securesign/operator/internal/utils/kubernetes/job"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func syncJobGeneration(j *batchv1.Job) (int64, error) {
	recorded := j.Annotations[tufObservedGenerationAnnotation]
	if recorded == "" {
		return 0, fmt.Errorf("sync job %s/%s is missing the %s annotation", j.Namespace, j.Name, tufObservedGenerationAnnotation)
	}
	generation, err := strconv.ParseInt(recorded, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("failed to parse sync job observed generation: %w", err)
	}
	return generation, nil
}

func syncJobRetryDeadline(j *batchv1.Job) (time.Time, error) {
	value, ok := j.Annotations[tufConstants.RetryAtAnnotation]
	if !ok {
		return time.Time{}, nil
	}
	retryAt, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid retry deadline on sync job %s/%s: %w", j.Namespace, j.Name, err)
	}
	return retryAt, nil
}

func deleteSyncJob(ctx context.Context, c client.Client, j *batchv1.Job) error {
	return client.IgnoreNotFound(c.Delete(ctx, j, client.Preconditions{UID: &j.UID}, client.PropagationPolicy(metav1.DeletePropagationBackground)))
}

func getTargetVersion(ctx context.Context, c client.Client, j *batchv1.Job) (int64, error) {
	pods, err := job.FindSuceededPods(ctx, c, *j)
	if err != nil {
		return -1, fmt.Errorf("failed to find succeeded pods: %w", err)
	}
	if len(pods) != 1 {
		return -1, fmt.Errorf("expected one succeeded pod, found %d", len(pods))
	}
	statuses := pods[0].Status.ContainerStatuses
	if len(statuses) == 0 || statuses[0].State.Terminated == nil || statuses[0].State.Terminated.Message == "" {
		return -1, fmt.Errorf("no result in terminated message")
	}
	var terminatedMessage struct {
		Targets struct {
			Version int64 `json:"version"`
		} `json:"targets"`
	}
	if err := json.Unmarshal([]byte(statuses[0].State.Terminated.Message), &terminatedMessage); err != nil {
		return -1, err
	}
	if terminatedMessage.Targets.Version < 1 {
		return -1, fmt.Errorf("invalid targets version: %d", terminatedMessage.Targets.Version)
	}
	return terminatedMessage.Targets.Version, nil
}
