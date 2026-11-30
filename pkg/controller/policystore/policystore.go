// Package policystore holds the currently effective namespace wide image
// comparison policies and the last valid per-container policy.
//
// The store is updated by the namespace watcher and read by the pod
// reconciler. Keeping the last valid options per container here means that an
// invalid annotation combination can be rejected while version checking keeps
// running on the previous valid policy.
package policystore

import (
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/namespacepolicy"
)

// containerKey identifies a single container (init or regular) of a pod.
type containerKey struct {
	pod           types.NamespacedName
	container     string
	containerType string
}

// Store is concurrency safe.
type Store struct {
	mu sync.RWMutex

	// namespacePolicies maps namespace name to its parsed policy. Entries are
	// removed when a namespace no longer carries any policy annotations.
	namespacePolicies map[string]*namespacepolicy.Policy

	// lastValidOptions keeps the last options that were successfully built
	// for a container, so an invalid update can fall back to them.
	lastValidOptions map[containerKey]*api.Options
}

// New returns an empty store.
func New() *Store {
	return &Store{
		namespacePolicies: map[string]*namespacepolicy.Policy{},
		lastValidOptions:  map[containerKey]*api.Options{},
	}
}

// SetNamespacePolicy stores the parsed policy for a namespace. A nil policy
// removes the entry, restoring the annotation-only behaviour for its pods.
func (s *Store) SetNamespacePolicy(namespace string, policy *namespacepolicy.Policy) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if policy == nil {
		delete(s.namespacePolicies, namespace)
		return
	}
	s.namespacePolicies[namespace] = policy
}

// GetNamespacePolicy returns the policy configured for the namespace, or nil
// when the namespace has no default rules.
func (s *Store) GetNamespacePolicy(namespace string) *namespacepolicy.Policy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.namespacePolicies[namespace]
}

// PolicyFromNamespace is a convenience that parses a namespace object and
// stores the resulting policy. Parse errors are returned so the caller can
// log the offending annotations; the previously stored policy is left
// untouched on error.
func (s *Store) PolicyFromNamespace(ns *corev1.Namespace) (*namespacepolicy.Policy, error) {
	policy, err := namespacepolicy.Parse(ns.Annotations)
	if err != nil {
		return policy, err
	}
	s.SetNamespacePolicy(ns.Name, policy)
	return policy, nil
}

// LastValidOptions returns the most recently committed effective options for
// the container, or nil when there is none yet.
func (s *Store) LastValidOptions(pod types.NamespacedName, container, containerType string) *api.Options {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastValidOptions[containerKey{pod: pod, container: container, containerType: containerType}]
}

// CommitValidOptions records the options that were successfully resolved for
// the container.
func (s *Store) CommitValidOptions(pod types.NamespacedName, container, containerType string, opts *api.Options) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastValidOptions[containerKey{pod: pod, container: container, containerType: containerType}] = opts
}

// ForgetPod drops every last-valid entry for the given pod. It must be called
// when the pod is deleted so the store does not grow indefinitely.
func (s *Store) ForgetPod(pod types.NamespacedName) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.lastValidOptions {
		if key.pod == pod {
			delete(s.lastValidOptions, key)
		}
	}
}
