package api

// PolicyField names a single search option field. The values are used in the
// namespace allow-tightening annotation and in error messages describing
// where an option (or a conflict) originated from.
const (
	FieldOverrideURL     = "override-url"
	FieldMatchRegex      = "match-regex"
	FieldPinMajor        = "pin-major"
	FieldPinMinor        = "pin-minor"
	FieldPinPatch        = "pin-patch"
	FieldUseSHA          = "use-sha"
	FieldResolveSHAToTag = "resolve-sha-to-tags"
	FieldUseMetaData     = "use-metadata"
)

// OptionSource identifies where a resolved container option came from.
type OptionSource string

const (
	// SourcePod means the effective value was set by a pod annotation.
	SourcePod OptionSource = "pod"
	// SourceNamespace means the effective value was inherited from the
	// namespace default annotations.
	SourceNamespace OptionSource = "namespace"
)
