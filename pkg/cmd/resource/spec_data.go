package resource

// OperationSpec is the self-describing definition of one API operation.
// Produced by codegen; consumed both by NewOperationCmd and future rich-output features.
type OperationSpec struct {
	Name             string // cobra command name, e.g. "create"
	Path             string // e.g. "/v1/customers"
	Method           string // e.g. "POST"
	IsPreview        bool
	ServerURL        string // non-empty for operations that use a different server
	RequestMediaType string
	Params           map[string]*ParamSpec
}

// JSONParamType is the ParamSpec type of a param whose flag takes a JSON value,
// such as an array of objects in a v2 request body.
const JSONParamType = "json"

// IndexPlaceholder is the path segment that stands for an array index in param
// names, e.g. "id_numbers.N.type". Users replace it with a real index, such as
// --id-numbers.0.type.
const IndexPlaceholder = "N"

// ParamSpec describes a single parameter of an API operation.
type ParamSpec struct {
	Type             string // "string" | "integer" | "boolean" | "number" | "array" | "clearable_object" | "json"
	ShortDescription string

	// Required is true when the parameter is unconditionally required by the API —
	// the parameter itself and every ancestor object in its dot-path must all be required.
	// A field that is required within an optional parent is not Required here, because the
	// parent need not be provided.
	Required bool

	// MostCommon is true when the parameter is worth surfacing in CLI help and tooling
	// even if not strictly required. The generator sets this via two heuristics:
	//   - Depth-0 params (no dots) explicitly listed in x-stripeMostCommon on the request body.
	//   - Depth-1 params (one dot) that are locally required within a depth-0 MostCommon
	//     object — i.e., if you are going to provide the parent, these fields are needed.
	// Depth 2+ params are never marked.
	MostCommon bool

	// Hidden is true for params the API documents only to gated users
	// (x-stripeNotPublic). Their flags are accepted but left out of help.
	Hidden bool

	Format string // e.g. "date-time", "unix-time"
	Enum   []EnumSpec
}

// EnumSpec describes a single valid value for an enum parameter.
type EnumSpec struct {
	Value string
}
