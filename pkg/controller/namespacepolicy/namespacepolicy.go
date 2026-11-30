// Package namespacepolicy parses the namespace wide default image search
// options from Namespace annotations.
//
// Namespace defaults use the same annotation keys as pod annotations but with
// the api.DefaultsSuffix appended, for example:
//
//	pin-major.version-checker.io/defaults: "1"
//
// The optional api.AllowTighteningAnnotationKey annotation lists the option
// fields that containers are explicitly allowed to tighten beyond the
// namespace defaults.
package namespacepolicy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jetstack/version-checker/pkg/api"
)

// Policy is the parsed namespace wide image comparison policy. A nil *Policy
// means the namespace does not configure any default rules.
type Policy struct {
	// Defaults are the options inherited by containers that do not set the
	// corresponding option themselves.
	Defaults *api.Options

	// AllowTightening maps each option field name to whether a container is
	// allowed to override that field with a stricter constraint.
	AllowTightening map[string]bool
}

// Parse builds a Policy from the annotations of a Namespace. A nil policy with
// no error is returned when the namespace carries no version-checker
// annotations, so existing pods keep their previous behaviour.
//
// All validation problems are accumulated into the returned error rather than
// failing on the first one, so callers can report every offending annotation.
func Parse(annotations map[string]string) (*Policy, error) {
	policy := &Policy{
		Defaults:        new(api.Options),
		AllowTightening: map[string]bool{},
	}

	var (
		errs      []string
		setNonSha bool
	)

	if v, ok := annotations[api.UseSHAAnnotationKey+api.DefaultsSuffix]; ok && v == "true" {
		policy.Defaults.UseSHA = true
	}
	if v, ok := annotations[api.ResolveSHAToTagsKey+api.DefaultsSuffix]; ok && v == "true" {
		policy.Defaults.ResolveSHAToTags = true
	}
	if v, ok := annotations[api.UseMetaDataAnnotationKey+api.DefaultsSuffix]; ok && v == "true" {
		setNonSha = true
		policy.Defaults.UseMetaData = true
	}
	if v, ok := annotations[api.MatchRegexAnnotationKey+api.DefaultsSuffix]; ok {
		setNonSha = true
		policy.Defaults.MatchRegex = &v
		matcher, err := regexp.Compile(v)
		if err != nil {
			errs = append(errs, fmt.Sprintf(
				"failed to compile regex at namespace annotation %q: %s",
				api.MatchRegexAnnotationKey+api.DefaultsSuffix, err))
		} else {
			policy.Defaults.RegexMatcher = matcher
		}
	}
	if v, ok := annotations[api.OverrideURLAnnotationKey+api.DefaultsSuffix]; ok {
		policy.Defaults.OverrideURL = &v
	}

	if v, ok := annotations[api.PinMajorAnnotationKey+api.DefaultsSuffix]; ok {
		setNonSha = true
		ma, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("failed to parse %s: %s",
				api.PinMajorAnnotationKey+api.DefaultsSuffix, err))
		} else {
			policy.Defaults.PinMajor = &ma
		}
	}
	if v, ok := annotations[api.PinMinorAnnotationKey+api.DefaultsSuffix]; ok {
		setNonSha = true
		if policy.Defaults.PinMajor == nil {
			errs = append(errs, fmt.Sprintf("unable to set %q without setting %q",
				api.PinMinorAnnotationKey+api.DefaultsSuffix,
				api.PinMajorAnnotationKey+api.DefaultsSuffix))
		} else if mi, err := strconv.ParseInt(v, 10, 64); err != nil {
			errs = append(errs, fmt.Sprintf("failed to parse %s: %s",
				api.PinMinorAnnotationKey+api.DefaultsSuffix, err))
		} else {
			policy.Defaults.PinMinor = &mi
		}
	}
	if v, ok := annotations[api.PinPatchAnnotationKey+api.DefaultsSuffix]; ok {
		setNonSha = true
		if policy.Defaults.PinMajor == nil || policy.Defaults.PinMinor == nil {
			errs = append(errs, fmt.Sprintf("unable to set %q without setting %q and %q",
				api.PinPatchAnnotationKey+api.DefaultsSuffix,
				api.PinMinorAnnotationKey+api.DefaultsSuffix,
				api.PinMajorAnnotationKey+api.DefaultsSuffix))
		} else if pa, err := strconv.ParseInt(v, 10, 64); err != nil {
			errs = append(errs, fmt.Sprintf("failed to parse %s: %s",
				api.PinPatchAnnotationKey+api.DefaultsSuffix, err))
		} else {
			policy.Defaults.PinPatch = &pa
		}
	}

	if policy.Defaults.UseSHA && setNonSha {
		errs = append(errs, fmt.Sprintf(
			"cannot define %q with any semver options on the namespace",
			api.UseSHAAnnotationKey+api.DefaultsSuffix))
	}

	if raw, ok := annotations[api.AllowTighteningAnnotationKey]; ok {
		for _, field := range strings.Split(raw, ",") {
			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}
			if !isKnownField(field) {
				errs = append(errs, fmt.Sprintf(
					"unknown option field %q in namespace annotation %q",
					field, api.AllowTighteningAnnotationKey))
				continue
			}
			policy.AllowTightening[field] = true
		}
	}

	if !hasVersionCheckerAnnotations(annotations) {
		return nil, nil
	}

	if len(errs) > 0 {
		return policy, fmt.Errorf("%s", strings.Join(errs, ", "))
	}

	return policy, nil
}

// hasVersionCheckerAnnotations reports whether the namespace configures any
// default option or the allow-tightening list at all.
func hasVersionCheckerAnnotations(annotations map[string]string) bool {
	for key := range annotations {
		if strings.HasSuffix(key, api.DefaultsSuffix) || key == api.AllowTighteningAnnotationKey {
			return true
		}
	}
	return false
}

func isKnownField(field string) bool {
	switch field {
	case api.FieldOverrideURL,
		api.FieldMatchRegex,
		api.FieldPinMajor,
		api.FieldPinMinor,
		api.FieldPinPatch,
		api.FieldUseSHA,
		api.FieldResolveSHAToTag,
		api.FieldUseMetaData:
		return true
	}
	return false
}
