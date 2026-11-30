package options

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/namespacepolicy"
)

const testContainer = "test-name"

func policyWith(defaults *api.Options, allow ...string) *namespacepolicy.Policy {
	allowed := map[string]bool{}
	for _, field := range allow {
		allowed[field] = true
	}
	return &namespacepolicy.Policy{
		Defaults:        defaults,
		AllowTightening: allowed,
	}
}

func TestOptions_NamespaceDefaultsInherited(t *testing.T) {
	t.Parallel()

	policy := policyWith(&api.Options{
		PinMajor:    int64p(1),
		PinMinor:    int64p(2),
		UseMetaData: true,
	})

	// No pod annotations at all: the namespace defaults are used verbatim.
	got, err := New(nil, policy).Options(testContainer)
	require.NoError(t, err)
	require.NotNil(t, got)

	assert.Equal(t, int64(1), *got.PinMajor)
	assert.Equal(t, int64(2), *got.PinMinor)
	assert.True(t, got.UseMetaData)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldPinMajor])
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldPinMinor])
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldUseMetaData])
}

func TestOptions_PodOverrideMarkedWithSource(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{PinMajor: int64p(1), PinMinor: int64p(2)},
		api.FieldPinMinor,
	)

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
		api.PinMinorAnnotationKey + "/" + testContainer: "3",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err, "pin minor is allowed but changing its value must be rejected as not a tightening")
}

func TestOptions_OverrideNotAllowedByNamespace(t *testing.T) {
	t.Parallel()

	// Namespace pins major 1; a different container pin is not allow-listed.
	policy := policyWith(&api.Options{PinMajor: int64p(1)})

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "2",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not allow tightening")
	assert.Contains(t, err.Error(), api.AllowTighteningAnnotationKey)
}

func TestOptions_RestatingDefaultNeedsNoPermission(t *testing.T) {
	t.Parallel()

	// The allow-tightening list is empty, but restating the exact namespace
	// value must still be accepted.
	policy := policyWith(&api.Options{PinMajor: int64p(1)})

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
	}

	got, err := New(annotations, policy).Options(testContainer)
	require.NoError(t, err)
	assert.Equal(t, int64(1), *got.PinMajor)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldPinMajor])
}

func TestOptions_TighteningPinHierarchy(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{PinMajor: int64p(1)},
		api.FieldPinMinor, api.FieldPinPatch,
	)

	annotations := map[string]string{
		// pin-major is restated (no permission needed), minor and patch are
		// genuine further tightenings.
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
		api.PinMinorAnnotationKey + "/" + testContainer: "2",
		api.PinPatchAnnotationKey + "/" + testContainer: "3",
	}

	got, err := New(annotations, policy).Options(testContainer)
	require.NoError(t, err)
	require.NotNil(t, got)

	assert.Equal(t, int64(1), *got.PinMajor)
	assert.Equal(t, int64(2), *got.PinMinor)
	assert.Equal(t, int64(3), *got.PinPatch)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldPinMajor])
	assert.Equal(t, api.SourcePod, got.Sources[api.FieldPinMinor])
	assert.Equal(t, api.SourcePod, got.Sources[api.FieldPinPatch])
}

func TestOptions_PinCannotWidenAcrossVersions(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{PinMajor: int64p(1), PinMinor: int64p(2)},
		api.FieldPinMajor, api.FieldPinMinor,
	)

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "2",
		api.PinMinorAnnotationKey + "/" + testContainer: "2",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pin major is fixed at 1")
}

func TestOptions_RegexCannotBeReplaced(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{MatchRegex: stringp(`v1\.2`)},
		api.FieldMatchRegex,
	)

	annotations := map[string]string{
		api.MatchRegexAnnotationKey + "/" + testContainer: `v3\..*`,
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "match regex cannot replace")
}

func TestOptions_RegexEqualValueAccepted(t *testing.T) {
	t.Parallel()

	// An empty allow-list still accepts an annotation that restates the
	// namespace regex verbatim.
	policy := policyWith(
		&api.Options{MatchRegex: stringp(`v1\.2`), RegexMatcher: regexp.MustCompile(`v1\.2`)},
	)

	annotations := map[string]string{
		api.MatchRegexAnnotationKey + "/" + testContainer: `v1\.2`,
	}

	got, err := New(annotations, policy).Options(testContainer)
	require.NoError(t, err)
	assert.Equal(t, `v1\.2`, *got.MatchRegex)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldMatchRegex])
}

func TestOptions_UseMetaDataTightening(t *testing.T) {
	t.Parallel()

	// Namespace allows metadata; container explicitly opting in must not be
	// allowed to widen beyond the namespace setting.
	t.Run("cannot enable when namespace disables", func(t *testing.T) {
		t.Parallel()

		policy := policyWith(&api.Options{}, api.FieldUseMetaData)
		annotations := map[string]string{
			api.UseMetaDataAnnotationKey + "/" + testContainer: "true",
		}

		_, err := New(annotations, policy).Options(testContainer)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "use-metadata cannot be enabled")
	})

	t.Run("inherits namespace true without annotation", func(t *testing.T) {
		t.Parallel()

		policy := policyWith(&api.Options{UseMetaData: true})
		got, err := New(nil, policy).Options(testContainer)
		require.NoError(t, err)
		assert.True(t, got.UseMetaData)
	})
}

func TestOptions_UseSHAConflictsWithNamespaceSemver(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{PinMajor: int64p(1)},
		api.FieldUseSHA,
	)

	annotations := map[string]string{
		api.UseSHAAnnotationKey + "/" + testContainer: "true",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "use-sha")
}

func TestOptions_NamespaceUseSHAWithContainerSemver(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{UseSHA: true},
		api.FieldPinMajor,
	)

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "use-sha")
}

func TestOptions_InvalidPodAnnotationsStillError(t *testing.T) {
	t.Parallel()

	// Even with a namespace policy, malformed pod annotations report their
	// source annotation.
	policy := policyWith(&api.Options{})

	annotations := map[string]string{
		api.PinMinorAnnotationKey + "/" + testContainer: "5",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), api.PinMinorAnnotationKey+"/"+testContainer)
}

func TestOptions_RejectedOverrideNamesContainerAndAllowList(t *testing.T) {
	t.Parallel()

	// An override for a field the namespace did not allow-list must name both
	// the offending container annotation and the namespace control that would
	// permit it, so the source of the invalid combination is unambiguous.
	policy := policyWith(&api.Options{PinMajor: int64p(1)})

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "2",
	}

	_, err := New(annotations, policy).Options(testContainer)
	require.Error(t, err)
	assert.Contains(t, err.Error(), testContainer)
	assert.Contains(t, err.Error(), api.PinMajorAnnotationKey+"/"+testContainer)
	assert.Contains(t, err.Error(), api.AllowTighteningAnnotationKey)
}

func TestOptions_NamespaceDefaultsResolveSHAToTags(t *testing.T) {
	t.Parallel()

	policy := policyWith(&api.Options{ResolveSHAToTags: true})

	got, err := New(nil, policy).Options(testContainer)
	require.NoError(t, err)
	assert.True(t, got.ResolveSHAToTags)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldResolveSHAToTag])
}

func TestOptions_OverrideURLInherited(t *testing.T) {
	t.Parallel()

	policy := policyWith(&api.Options{OverrideURL: stringp("mirror.example.io/nginx")})

	got, err := New(nil, policy).Options(testContainer)
	require.NoError(t, err)
	require.NotNil(t, got.OverrideURL)
	assert.Equal(t, "mirror.example.io/nginx", *got.OverrideURL)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldOverrideURL])
}

func TestOptions_ContainerTighteningMarkedPodSource(t *testing.T) {
	t.Parallel()

	policy := policyWith(
		&api.Options{PinMajor: int64p(1)},
		api.FieldPinMinor,
	)

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
		api.PinMinorAnnotationKey + "/" + testContainer: "2",
	}

	got, err := New(annotations, policy).Options(testContainer)
	require.NoError(t, err)
	assert.Equal(t, api.SourceNamespace, got.Sources[api.FieldPinMajor])
	assert.Equal(t, api.SourcePod, got.Sources[api.FieldPinMinor])
}

func TestOptions_NilPolicyKeepsHistoricalBehaviour(t *testing.T) {
	t.Parallel()

	annotations := map[string]string{
		api.PinMajorAnnotationKey + "/" + testContainer: "1",
	}

	got, err := New(annotations, nil).Options(testContainer)
	require.NoError(t, err)
	assert.Equal(t, int64(1), *got.PinMajor)
	assert.Nil(t, got.Sources, "Sources must stay nil without a namespace policy")
}
