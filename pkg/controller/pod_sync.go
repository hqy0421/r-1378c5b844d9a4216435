package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8stypes "k8s.io/apimachinery/pkg/types"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/namespacepolicy"
	"github.com/jetstack/version-checker/pkg/controller/options"
	versionerrors "github.com/jetstack/version-checker/pkg/version/errors"
)

// sync will enqueue a given pod to run against the version checker.
func (c *PodReconciler) sync(ctx context.Context, pod *corev1.Pod) error {
	log := c.Log.WithFields(logrus.Fields{"name": pod.Name, "namespace": pod.Namespace})

	var policy *namespacepolicy.Policy
	if c.PolicyStore != nil {
		var err error
		policy, err = c.resolveNamespacePolicy(ctx, pod.Namespace, log)
		if err != nil {
			// An invalid namespace policy is reported but does not block the pod:
			// the store keeps the last valid policy and containers fall back to
			// their annotations or the previous effective options.
			log.Error(err)
		}
	}

	builder := options.New(pod.Annotations, policy)

	var errs []string
	for _, container := range pod.Spec.InitContainers {
		if err := c.syncContainer(ctx, log, builder, pod, &container, "init"); err != nil {
			errs = append(errs, err.Error())
		}
	}
	for _, container := range pod.Spec.Containers {
		if err := c.syncContainer(ctx, log, builder, pod, &container, "container"); err != nil {
			errs = append(errs, err.Error())
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("failed to sync pod %s/%s: %s",
			pod.Namespace, pod.Name, strings.Join(errs, ","))
	}

	return nil
}

// resolveNamespacePolicy fetches the Namespace object, parses its policy
// annotations and keeps the resulting policy in the store. Parse errors are
// returned while the previously stored policy remains in force; a missing
// namespace simply yields no policy.
func (c *PodReconciler) resolveNamespacePolicy(ctx context.Context, namespace string, log *logrus.Entry) (*namespacepolicy.Policy, error) {
	ns := &corev1.Namespace{}
	err := c.Get(ctx, k8stypes.NamespacedName{Name: namespace}, ns)
	if apierrors.IsNotFound(err) {
		c.PolicyStore.SetNamespacePolicy(namespace, nil)
		return nil, nil
	}
	if err != nil {
		// On a transient API error, reuse whatever policy we already hold.
		log.WithError(err).Warn("failed to fetch namespace, reusing cached policy")
		return c.PolicyStore.GetNamespacePolicy(namespace), nil
	}

	policy, parseErr := namespacepolicy.Parse(ns.Annotations)
	if parseErr != nil {
		// Keep the last valid namespace policy and surface the bad source.
		log.WithError(parseErr).Errorf("invalid namespace policy on %q, keeping the last valid policy", namespace)
		return c.PolicyStore.GetNamespacePolicy(namespace),
			fmt.Errorf("namespace %q policy invalid: %w", namespace, parseErr)
	}

	c.PolicyStore.SetNamespacePolicy(namespace, policy)
	return policy, nil
}

// syncContainer will enqueue a given container to check the version.
func (c *PodReconciler) syncContainer(ctx context.Context,
	log *logrus.Entry,
	builder *options.Builder,
	pod *corev1.Pod,
	container *corev1.Container,
	containerType string,
) error {
	// If not enabled, exit early
	if !builder.IsEnabled(c.defaultTestAll, container.Name) {
		c.Metrics.RemoveImage(pod.Namespace, pod.Name, container.Name, containerType)
		return nil
	}

	opts, err := builder.Options(container.Name)
	if err != nil {
		// The invalid combination names its source (pod annotation or
		// namespace default). Fall back to the last valid policy for this
		// container instead of dropping the version check.
		var lastValid *api.Options
		if c.PolicyStore != nil {
			lastValid = c.PolicyStore.LastValidOptions(podNamespacedName(pod), container.Name, containerType)
		}
		if lastValid == nil {
			return fmt.Errorf("failed to build options from annotations for %q: %s",
				container.Name, err)
		}
		log.WithError(err).Errorf(
			"invalid options for container %q, continuing with the last valid policy",
			container.Name)
		opts = lastValid
	} else if c.PolicyStore != nil {
		c.PolicyStore.CommitValidOptions(podNamespacedName(pod), container.Name, containerType, opts)
	}

	log = log.WithField("container", container.Name)
	log.Debug("processing container image")

	err = c.checkContainer(ctx, log, pod, container, containerType, opts)
	// Don't re-sync, if no version found meeting search criteria
	if versionerrors.IsNoVersionFound(err) {
		log.Error(err.Error())
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to check container image %q: %s",
			container.Name, err)
	}

	return nil
}

// checkContainer will check the given container and options, and update
// metrics according to the result.
func (c *PodReconciler) checkContainer(ctx context.Context, log *logrus.Entry,
	pod *corev1.Pod,
	container *corev1.Container,
	containerType string,
	opts *api.Options,
) error {
	startTime := time.Now()
	defer func() {
		c.Metrics.RegisterImageDuration(pod.Namespace, pod.Name, container.Name, container.Image, startTime)
	}()

	result, err := c.VersionChecker.Container(ctx, log, pod, container, opts)
	if err != nil {
		// Report the error using ErrorsReporting
		c.Metrics.ReportError(pod.Namespace, pod.Name, container.Name, container.Image)
		return err
	}

	// If no result ready yet, exit early
	if result == nil {
		return nil
	}

	if result.IsLatest {
		log.Debugf("image is latest %s:%s",
			result.ImageURL, result.CurrentVersion)
	} else {
		log.Debugf("image is not latest %s: %s -> %s",
			result.ImageURL, result.CurrentVersion, result.LatestVersion)
	}

	c.Metrics.AddImage(pod.Namespace, pod.Name,
		container.Name, containerType,
		result.ImageURL, result.IsLatest,
		result.CurrentVersion, result.LatestVersion,
	)

	c.Metrics.ImageTimestamp(pod.Namespace, pod.Name,
		container.Name, containerType,
		result.ImageURL, result.Timestamp,
	)

	if result.Available != nil {
		c.Metrics.ImageAvailable(pod.Namespace, pod.Name,
			container.Name, containerType,
			result.ImageURL, *result.Available,
		)
	}

	return nil
}

func podNamespacedName(pod *corev1.Pod) k8stypes.NamespacedName {
	return k8stypes.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}
}
