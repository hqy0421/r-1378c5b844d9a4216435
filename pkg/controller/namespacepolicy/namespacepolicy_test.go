package namespacepolicy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		annotations     map[string]string
		expNil          bool
		expDefaults     *api.Options
		expAllow        map[string]bool
		expErrSubstring string
	}{
		"no annotations means no policy": {
			annotations: nil,
			expNil:      true,
		},
		"unrelated annotations mean no policy": {
			annotations: map[string]string{"foo/bar": "baz"},
			expNil:      true,
		},
		"namespace pin defaults": {
			annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
				api.PinMinorAnnotationKey + api.DefaultsSuffix: "2",
			},
			expDefaults: &api.Options{
				PinMajor: int64p(1),
				PinMinor: int64p(2),
			},
		},
		"namespace regex and use metadata": {
			annotations: map[string]string{
				api.MatchRegexAnnotationKey + api.DefaultsSuffix:  `v1\.2`,
				api.UseMetaDataAnnotationKey + api.DefaultsSuffix: "true",
			},
			expDefaults: &api.Options{
				MatchRegex:  stringp(`v1\.2`),
				UseMetaData: true,
			},
		},
		"namespace use sha": {
			annotations: map[string]string{
				api.UseSHAAnnotationKey + api.DefaultsSuffix: "true",
			},
			expDefaults: &api.Options{UseSHA: true},
		},
		"allow tightening list": {
			annotations: map[string]string{
				api.AllowTighteningAnnotationKey: "pin-major,pin-minor",
			},
			expDefaults: new(api.Options),
			expAllow:    map[string]bool{api.FieldPinMajor: true, api.FieldPinMinor: true},
		},
		"invalid pin minor without pin major": {
			annotations: map[string]string{
				api.PinMinorAnnotationKey + api.DefaultsSuffix: "2",
			},
			expErrSubstring: "without setting",
		},
		"invalid regex": {
			annotations: map[string]string{
				api.MatchRegexAnnotationKey + api.DefaultsSuffix: "(",
			},
			expErrSubstring: "failed to compile regex",
		},
		"use sha with semver option": {
			annotations: map[string]string{
				api.UseSHAAnnotationKey + api.DefaultsSuffix:   "true",
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
			expErrSubstring: "cannot define",
		},
		"unknown allow-tightening field": {
			annotations: map[string]string{
				api.AllowTighteningAnnotationKey: "nonsense",
			},
			expErrSubstring: "unknown option field",
		},
		"multiple errors are accumulated": {
			annotations: map[string]string{
				api.PinPatchAnnotationKey + api.DefaultsSuffix: "bad",
				api.AllowTighteningAnnotationKey:               "nonsense",
			},
			expErrSubstring: "unknown option field",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			policy, err := Parse(test.annotations)

			if test.expErrSubstring != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), test.expErrSubstring)
				require.NotNil(t, policy)
				return
			}
			require.NoError(t, err)

			if test.expNil {
				assert.Nil(t, policy)
				return
			}

			require.NotNil(t, policy)
			if test.expDefaults != nil {
				assertOptionsEqual(t, test.expDefaults, policy.Defaults)
			}
			if test.expAllow != nil {
				assert.Equal(t, test.expAllow, policy.AllowTightening)
			}
		})
	}
}

func assertOptionsEqual(t *testing.T, expected, actual *api.Options) {
	t.Helper()
	assert.Equal(t, expected.UseSHA, actual.UseSHA)
	assert.Equal(t, expected.ResolveSHAToTags, actual.ResolveSHAToTags)
	assert.Equal(t, expected.UseMetaData, actual.UseMetaData)
	assert.Equal(t, expected.MatchRegex, actual.MatchRegex)
	assert.Equal(t, expected.OverrideURL, actual.OverrideURL)
	assert.Equal(t, expected.PinMajor, actual.PinMajor)
	assert.Equal(t, expected.PinMinor, actual.PinMinor)
	assert.Equal(t, expected.PinPatch, actual.PinPatch)
}

func int64p(i int64) *int64    { return &i }
func stringp(s string) *string { return &s }
