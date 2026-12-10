# Input validation

All input validation inside router API must follow this patterns and rules

- Request input should a struct and validation should be done as much as possible with field tags annotations
- Error checking should be done automatically and not require hand-written checks inside controllers
- Avoid manual input validation as much as possible, rely on struct fields annotations instead
- A rule on one value that Huma has no tag for is a `validate:"..."` tag: `validate:"notblank"` refuses a text of only spaces ("HTTP API" in `AGENTS.md`)
- For a rule across fields, or a value that must be parsed, give the request type a `Validate(ctx context.Context) error` method
- `Validate` returns `field.Errors` for a 400 `validation_failed`, or an `apierr.APIError` when the refusal needs its own status or code
- Input fields must be pointer types for optional fields and value type for required fields (eg. body)
- Support server-side only field via struct-tag and return an error when they are provided by on a client-side request
- Do not use `UnmarshalJSON` to perform input validation


```golang
// Operation envelope: required path param and required Body are value types
// (never *CreateWidgetRequest with required:"true").
type createWidgetRequest struct {
	ProjectID string `path:"project_id" pattern:"^[a-z0-9_-]{1,64}$"`
	DryRun    *bool  `query:"dry_run"`
	Body      CreateWidgetRequest
}

type WidgetTarget struct {
	URL     string `json:"url" format:"uri" maxLength:"2048"`
	Timeout *int   `json:"timeout_ms,omitempty" minimum:"100" maximum:"30000"`
}

type CreateWidgetRequest struct {
	// --- Scalar field validation ---
	// Required fields are value types; optional fields are pointers.
	Name        string   `json:"name" minLength:"1" maxLength:"80" pattern:"^[a-zA-Z0-9_-]+$" patternDescription:"letters, digits, _ and -"`
	Title       string   `json:"title" maxLength:"200" validate:"notblank"`
	Mode        string   `json:"mode" enum:"fast,balanced,accurate"`
	Temperature *float64 `json:"temperature,omitempty" minimum:"0" maximum:"2"`
	StartAt     *string  `json:"start_at,omitempty" format:"date-time"`
	EndAt       *string  `json:"end_at,omitempty" format:"date-time"`

	// --- Slice & map validation ---
	// minItems / maxItems / uniqueItems constrain the slice itself;
	// minLength / maxLength / pattern on []string apply to each element.
	Scopes  []string          `json:"scopes" minItems:"1" maxItems:"16" uniqueItems:"true" minLength:"1" maxLength:"64"`
	Targets *[]WidgetTarget   `json:"targets,omitempty" maxItems:"8"`
	Labels  *map[string]string `json:"labels,omitempty" minProperties:"1" maxProperties:"32" maxLength:"128"`

	// --- Server-side only fields ---
	// Must be a pointer, slice, map, or interface so nil unambiguously means "not sent".
	// The router refuses client-side requests that send any of these with 403 server_side_only:
	//   "field model can only be sent using server-side authentication"
	Model     *string            `json:"model,omitempty" serverside:"true"`
	CostTags  *map[string]string `json:"cost_tags,omitempty" maxProperties:"16" serverside:"true"`
	Overrides *WidgetOverrides   `json:"overrides,omitempty"`
}

type WidgetOverrides struct {
	// Nested serverside fields are also detected automatically; if sent by a device,
	// the refusal names the full path:
	//   "field overrides.max_tokens can only be sent using server-side authentication"
	MaxTokens *int `json:"max_tokens,omitempty" minimum:"1" maximum:"128000" serverside:"true"`
}

// --- Custom validation with Validate ---
// Runs after Huma checks struct tags, before the handler. Keep it free of DB/store
// lookups; return field.Errors for a 400 validation_failed, or an apierr.APIError when
// a custom status/code is needed.
func (r *CreateWidgetRequest) Validate(_ context.Context) error {
	var windowErr, labelErr *field.Error

	// 1. Cross-field validation (e.g. end_at must be after start_at)
	if r.StartAt != nil && r.EndAt != nil {
		start, err1 := time.Parse(time.RFC3339, *r.StartAt)
		end, err2 := time.Parse(time.RFC3339, *r.EndAt)
		if err1 == nil && err2 == nil && !end.After(start) {
			windowErr = field.Invalid("end_at", "must be after start_at", *r.EndAt)
		}
	}

	// 2. Map key / element validation that tags cannot express
	if r.Labels != nil {
		for k := range *r.Labels {
			if strings.HasPrefix(k, "internal_") {
				labelErr = field.Invalid("labels."+k, "reserved prefix internal_", nil)
				break
			}
		}
	}

	return field.List(windowErr, labelErr).Err()
}

// New operations are controllers registered on *routing.Router.
// See .claude/skills/go/routes.md and acceleration/internal/api/AGENTS.md.
func Register(route *routing.Router, d deps.Container) {
	route.Post("/v1/projects/{project_id}/widgets", controller.CreateWidget{Deps: d})
}
```

## Descriptions

The `doc:` tag of a field, the description of a type (`TransformSchema`), the values of an enum (`namedEnum`) and the summary and description of an operation go into `openapi.yaml`, into each SDK and into the API reference.

- Write one or two sentences in ASD-STE100. Try to use 200 characters or less.
- For a field, give the data that applies: what the value is, its unit or format, and what the router does if the caller does not send the field. `The maximum duration of the call, in seconds. If you do not send it, the call has no limit.` For a required ID, the first part is sufficient: `The ID of the voice.`
- For an optional field, the last sentence tells what occurs if the caller does not send it.
- Do not tell what the router does not do yet.
- Start the description of a field with a noun phrase. For a boolean, start with `If true, ...`.
- Do not repeat the data of a tag: required, `default`, `minimum`, `maximum`, `enum`, `pattern`, `readOnly`.
- Write the names of other fields as they are in the JSON.
- Do not give history or reasons. If the router does not read a field, give it the `deprecated` tag and one sentence: `Deprecated: use connectors.`
- Do not give internal details: no Go package, table, Redis key, or how the router calculates the value.
- A type: one sentence about what the object is. An enum value: one short phrase.
- An operation: the summary is a verb and an object (`Create a voice`). The description tells, in one to three sentences, what the operation does, whether a client device can call it, and what it changes.
- One exception: the description of the `code` field of `APIError` keeps its list of codes until a docs page holds that list. Until then, it is the only list that a client has. When you add a code, add it to this list.
