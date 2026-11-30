package options

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/namespacepolicy"
)

// Builder is a struct for building container search options.
type Builder struct {
	ans    map[string]string
	policy *namespacepolicy.Policy
}

type optionsHandler func(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error

// New contructs a new Builder. The policy may be nil when the namespace does
// not configure any default image comparison rules; in that case the builder
// behaves exactly like the annotation only builder.
func New(annotations map[string]string, policy *namespacepolicy.Policy) *Builder {
	return &Builder{
		ans:    annotations,
		policy: policy,
	}
}

// Options will build the effective tag options for the given container based
// on its pod annotations and, when present, the namespace defaults.
//
// Container annotations take precedence over namespace defaults for the
// fields they set, but an override is only accepted when:
//   - the namespace explicitly allows the field to be tightened, and
//   - the override narrows the candidate set rather than widening it.
//
// Every returned error names the annotation or field it originates from, so
// callers can keep using the last valid policy while surfacing the source of
// the invalid combination.
func (b *Builder) Options(name string) (*api.Options, error) {
	podOpts, setFields, podErrs := b.resolvePodOptions(name)

	var errs []string
	errs = append(errs, podErrs...)

	if b.policy == nil {
		if len(errs) > 0 {
			return nil, errors.New(strings.Join(errs, ", "))
		}
		// No namespace policy: keep the historical output exactly.
		return podOpts, nil
	}

	effective, mergeErrs := b.mergeWithDefaults(name, podOpts, setFields)
	errs = append(errs, mergeErrs...)

	// UseSHA cannot be combined with any semver options, regardless of which
	// source contributed them.
	if effective.UseSHA && b.hasNonShaOption(effective) {
		errs = append(errs,
			fmt.Sprintf("cannot define %q with any semver options", b.index(name, api.UseSHAAnnotationKey)))
	}

	if len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, ", "))
	}

	return effective, nil
}

// resolvePodOptions parses the pod annotations for one container and reports
// which option fields were explicitly set, alongside every parse error.
func (b *Builder) resolvePodOptions(name string) (*api.Options, map[string]bool, []string) {
	var (
		opts      api.Options
		errs      []string
		setNonSha bool
		setFields = map[string]bool{}
	)

	handlers := []optionsHandler{
		b.handleSHAOption,
		b.handleSHAToTagOption,
		b.handleMetadataOption,
		b.handleRegexOption,
		b.handlePinMajorOption,
		b.handlePinMinorOption,
		b.handlePinPatchOption,
		b.handleOverrideURLOption,
	}

	for _, handler := range handlers {
		if err := handler(name, &opts, setFields, &setNonSha, &errs); err != nil {
			errs = append(errs, err.Error())
		}
	}

	if opts.UseSHA && setNonSha {
		errs = append(errs,
			fmt.Sprintf("cannot define %q with any semver options", b.index(name, api.UseSHAAnnotationKey)))
	}

	return &opts, setFields, errs
}

// mergeWithDefaults combines the namespace defaults with the container
// overrides, rejecting overrides that are not permitted or that loosen the
// namespace constraints.
func (b *Builder) mergeWithDefaults(name string, podOpts *api.Options, setFields map[string]bool) (*api.Options, []string) {
	var errs []string

	defaults := b.policy.Defaults
	effective := cloneOptions(defaults)
	effective.Sources = map[string]api.OptionSource{}

	for field := range setFields {
		// Restating the exact value already mandated by the namespace default
		// is not an override: it needs no permission and stays namespace sourced.
		// This also lets containers satisfy the pin hierarchy (a patch pin
		// annotation must be accompanied by major and minor annotations)
		// without every restated field having to be allow-listed.
		if b.matchesDefault(field, podOpts, defaults) {
			continue
		}

		if !b.policy.AllowTightening[field] {
			errs = append(errs, fmt.Sprintf(
				"container %q sets %q but the namespace does not allow tightening this field (add it to %q)",
				name, b.fieldAnnotation(name, field), api.AllowTighteningAnnotationKey))
			continue
		}

		if err := b.applyOverride(field, effective, podOpts); err != nil {
			errs = append(errs, fmt.Sprintf("container %q override for %q rejected: %s",
				name, b.fieldAnnotation(name, field), err))
			continue
		}
	}

	effective.Sources = b.markSources(effective, podOpts, setFields, defaults)

	return effective, errs
}

// matchesDefault reports whether the container provided value for a field is
// identical to the namespace default, i.e. the annotation merely restates an
// inherited constraint rather than tightening it.
func (b *Builder) matchesDefault(field string, pod, defaults *api.Options) bool {
	switch field {
	case api.FieldUseSHA:
		return pod.UseSHA && defaults.UseSHA
	case api.FieldResolveSHAToTag:
		return pod.ResolveSHAToTags && defaults.ResolveSHAToTags
	case api.FieldUseMetaData:
		return pod.UseMetaData && defaults.UseMetaData
	case api.FieldMatchRegex:
		return pod.MatchRegex != nil && defaults.MatchRegex != nil &&
			*pod.MatchRegex == *defaults.MatchRegex
	case api.FieldOverrideURL:
		return pod.OverrideURL != nil && defaults.OverrideURL != nil &&
			*pod.OverrideURL == *defaults.OverrideURL
	case api.FieldPinMajor:
		return pod.PinMajor != nil && defaults.PinMajor != nil &&
			*pod.PinMajor == *defaults.PinMajor
	case api.FieldPinMinor:
		return pod.PinMinor != nil && defaults.PinMinor != nil &&
			*pod.PinMinor == *defaults.PinMinor
	case api.FieldPinPatch:
		return pod.PinPatch != nil && defaults.PinPatch != nil &&
			*pod.PinPatch == *defaults.PinPatch
	}
	return false
}

// applyOverride copies one container provided field onto the effective
// options, verifying that it narrows the candidate set allowed by the
// namespace defaults.
func (b *Builder) applyOverride(field string, effective, pod *api.Options) error {
	switch field {
	case api.FieldPinMajor:
		// The namespace already pins a major version, so the container cannot
		// move it to another major: that would widen or shift the candidate set.
		if effective.PinMajor != nil {
			if pod.PinMajor == nil || *pod.PinMajor != *effective.PinMajor {
				return fmt.Errorf("pin major is fixed at %d by the namespace and cannot be changed",
					*effective.PinMajor)
			}
		}
		effective.PinMajor = pod.PinMajor
	case api.FieldPinMinor:
		// A minor pin is only a tightening when it keeps the namespace major
		// pin and either adds the first minor pin or repeats the existing one.
		if effective.PinMajor == nil || pod.PinMajor == nil ||
			*pod.PinMajor != *effective.PinMajor {
			return fmt.Errorf("pin minor requires keeping the namespace pin major at %d",
				*effective.PinMajor)
		}
		if effective.PinMinor != nil &&
			(pod.PinMinor == nil || *pod.PinMinor != *effective.PinMinor) {
			return fmt.Errorf("pin minor is fixed at %d by the namespace and cannot be changed",
				*effective.PinMinor)
		}
		effective.PinMinor = pod.PinMinor
	case api.FieldPinPatch:
		// A patch pin tightens only on top of unchanged namespace major/minor
		// pins.
		if effective.PinMajor == nil || effective.PinMinor == nil ||
			pod.PinMajor == nil || pod.PinMinor == nil ||
			*pod.PinMajor != *effective.PinMajor ||
			*pod.PinMinor != *effective.PinMinor {
			return fmt.Errorf("pin patch requires keeping the namespace pin major and pin minor")
		}
		if effective.PinPatch != nil &&
			(pod.PinPatch == nil || *pod.PinPatch != *effective.PinPatch) {
			return fmt.Errorf("pin patch is fixed at %d by the namespace and cannot be changed",
				*effective.PinPatch)
		}
		effective.PinPatch = pod.PinPatch
	case api.FieldMatchRegex:
		if effective.MatchRegex != nil && *effective.MatchRegex != *pod.MatchRegex {
			return fmt.Errorf("match regex cannot replace namespace regex %q, it may only add further pins",
				*effective.MatchRegex)
		}
		effective.MatchRegex = pod.MatchRegex
		effective.RegexMatcher = pod.RegexMatcher
	case api.FieldUseMetaData:
		// The only possible tightening is to exclude metadata tags while the
		// namespace allows them. Re-enabling metadata would widen the set.
		if pod.UseMetaData && !effective.UseMetaData {
			return fmt.Errorf("use-metadata cannot be enabled once the namespace excludes metadata tags")
		}
		effective.UseMetaData = pod.UseMetaData
	case api.FieldUseSHA:
		// A conflict with namespace semver options is reported by the final
		// UseSHA validation, with the full effective options in hand.
		effective.UseSHA = pod.UseSHA
	case api.FieldResolveSHAToTag:
		effective.ResolveSHAToTags = pod.ResolveSHAToTags
	case api.FieldOverrideURL:
		effective.OverrideURL = pod.OverrideURL
	}
	return nil
}

// hasNonShaOption reports whether any semver restricting option is set.
func (b *Builder) hasNonShaOption(opts *api.Options) bool {
	return opts.UseMetaData ||
		opts.MatchRegex != nil ||
		opts.PinMajor != nil ||
		opts.PinMinor != nil ||
		opts.PinPatch != nil
}

// markSources records the origin of every field present in the effective
// options. Fields genuinely set (and tightened) by the container are pod
// sourced, the rest were inherited from (or restated from) the namespace
// defaults.
func (b *Builder) markSources(effective, podOpts *api.Options, setFields map[string]bool, defaults *api.Options) map[string]api.OptionSource {
	sources := map[string]api.OptionSource{}

	mark := func(field string, present bool) {
		if !present {
			return
		}
		// An annotation that merely restates the namespace default keeps the
		// namespace as its source; only genuine overrides are pod sourced.
		if setFields[field] && !b.matchesDefault(field, podOpts, defaults) {
			sources[field] = api.SourcePod
		} else if defaults != nil {
			sources[field] = api.SourceNamespace
		}
	}

	mark(api.FieldUseSHA, effective.UseSHA)
	mark(api.FieldResolveSHAToTag, effective.ResolveSHAToTags)
	mark(api.FieldUseMetaData, effective.UseMetaData)
	mark(api.FieldMatchRegex, effective.MatchRegex != nil)
	mark(api.FieldOverrideURL, effective.OverrideURL != nil)
	mark(api.FieldPinMajor, effective.PinMajor != nil)
	mark(api.FieldPinMinor, effective.PinMinor != nil)
	mark(api.FieldPinPatch, effective.PinPatch != nil)

	return sources
}

func (b *Builder) handleSHAOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if useSHA, ok := b.ans[b.index(name, api.UseSHAAnnotationKey)]; ok && useSHA == "true" {
		opts.UseSHA = true
		setFields[api.FieldUseSHA] = true
	}
	return nil
}

func (b *Builder) handleSHAToTagOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if ResolveSHAToTags, ok := b.ans[b.index(name, api.ResolveSHAToTagsKey)]; ok && ResolveSHAToTags == "true" {
		opts.ResolveSHAToTags = true
		setFields[api.FieldResolveSHAToTag] = true
	}
	return nil
}

func (b *Builder) handleMetadataOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if useMetaData, ok := b.ans[b.index(name, api.UseMetaDataAnnotationKey)]; ok && useMetaData == "true" {
		*setNonSha = true
		opts.UseMetaData = true
		setFields[api.FieldUseMetaData] = true
	}
	return nil
}

func (b *Builder) handleRegexOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if matchRegex, ok := b.ans[b.index(name, api.MatchRegexAnnotationKey)]; ok {
		*setNonSha = true
		setFields[api.FieldMatchRegex] = true
		opts.MatchRegex = &matchRegex

		regexMatcher, err := regexp.Compile(matchRegex)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("failed to compile regex at annotation %q: %s", api.MatchRegexAnnotationKey, err))
		} else {
			opts.RegexMatcher = regexMatcher
		}
	}
	return nil
}

func (b *Builder) handlePinMajorOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if pinMajor, ok := b.ans[b.index(name, api.PinMajorAnnotationKey)]; ok {
		*setNonSha = true
		setFields[api.FieldPinMajor] = true
		ma, err := strconv.ParseInt(pinMajor, 10, 64)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("failed to parse %s: %s", b.index(name, api.PinMajorAnnotationKey), err))
		} else {
			opts.PinMajor = &ma
		}
	}
	return nil
}

func (b *Builder) handlePinMinorOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if pinMinor, ok := b.ans[b.index(name, api.PinMinorAnnotationKey)]; ok {
		*setNonSha = true
		setFields[api.FieldPinMinor] = true
		if opts.PinMajor == nil {
			*errs = append(*errs, fmt.Sprintf("unable to set %q without setting %q", b.index(name, api.PinMinorAnnotationKey), b.index(name, api.PinMajorAnnotationKey)))
		} else {
			mi, err := strconv.ParseInt(pinMinor, 10, 64)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("failed to parse %s: %s", b.index(name, api.PinMinorAnnotationKey), err))
			} else {
				opts.PinMinor = &mi
			}
		}
	}
	return nil
}

func (b *Builder) handlePinPatchOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if pinPatch, ok := b.ans[b.index(name, api.PinPatchAnnotationKey)]; ok {
		*setNonSha = true
		setFields[api.FieldPinPatch] = true
		if opts.PinMajor == nil || opts.PinMinor == nil {
			*errs = append(*errs, fmt.Sprintf("unable to set %q without setting %q and %q", b.index(name, api.PinPatchAnnotationKey), b.index(name, api.PinMinorAnnotationKey), b.index(name, api.PinMajorAnnotationKey)))
		} else {
			pa, err := strconv.ParseInt(pinPatch, 10, 64)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("failed to parse %s: %s", b.index(name, api.PinPatchAnnotationKey), err))
			} else {
				opts.PinPatch = &pa
			}
		}
	}
	return nil
}

func (b *Builder) handleOverrideURLOption(name string, opts *api.Options, setFields map[string]bool, setNonSha *bool, errs *[]string) error {
	if overrideURL, ok := b.ans[b.index(name, api.OverrideURLAnnotationKey)]; ok {
		opts.OverrideURL = &overrideURL
		setFields[api.FieldOverrideURL] = true
	}
	return nil
}

// IsEnabled will return whether the container has the enabled annotation set.
// Will fall back to default, if not set true/false.
func (b *Builder) IsEnabled(defaultEnabled bool, name string) bool {
	switch b.ans[b.index(name, api.EnableAnnotationKey)] {
	case "true":
		return true
	case "false":
		return false
	default:
		return defaultEnabled
	}
}

// fieldAnnotation returns the pod annotation key for the given option field.
func (b *Builder) fieldAnnotation(name, field string) string {
	return field + ".version-checker.io/" + name
}

// index returns the annotation index give the API annotaion key.
func (b *Builder) index(containerName, annotationName string) string {
	return annotationName + "/" + containerName
}

// cloneOptions returns a shallow copy of the given options with the pointer
// fields detached, so mutating the copy never alters the namespace defaults.
func cloneOptions(in *api.Options) *api.Options {
	if in == nil {
		return new(api.Options)
	}
	out := *in
	if in.MatchRegex != nil {
		v := *in.MatchRegex
		out.MatchRegex = &v
	}
	if in.OverrideURL != nil {
		v := *in.OverrideURL
		out.OverrideURL = &v
	}
	if in.PinMajor != nil {
		v := *in.PinMajor
		out.PinMajor = &v
	}
	if in.PinMinor != nil {
		v := *in.PinMinor
		out.PinMinor = &v
	}
	if in.PinPatch != nil {
		v := *in.PinPatch
		out.PinPatch = &v
	}
	return &out
}
