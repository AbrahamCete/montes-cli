package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/AbrahamCete/montes-cli/internal/iepnb"
	"github.com/AbrahamCete/montes-cli/internal/jsonx"
	"github.com/AbrahamCete/montes-cli/internal/safe"
)

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

func parseObjectNoDuplicateKeys(raw []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, errors.New("expected JSON object")
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errors.New("expected string key")
		}
		if _, exists := fields[key]; exists {
			return nil, errors.New("duplicate key")
		}
		if len(fields) >= maxMCPObjectKeys {
			return nil, errors.New("object key limit exceeded")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		fields[key] = val
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return nil, errors.New("unterminated JSON object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing tokens")
	}
	return fields, nil
}

func validateMetaObject(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("_meta must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	if v, ok := fields["progressToken"]; ok && !isValidProgressToken(v) {
		return errors.New("_meta.progressToken must be a string or integer")
	}
	return nil
}

func isValidProgressToken(raw json.RawMessage) bool {
	tv := trimJSONWhitespace(raw)
	if len(tv) == 0 {
		return false
	}
	if tv[0] == '"' {
		if jsonx.HasUnpairedSurrogateEscape(tv) {
			return false
		}
		var s string
		return json.Unmarshal(tv, &s) == nil
	}
	if (tv[0] >= '0' && tv[0] <= '9') || tv[0] == '-' {
		_, err := jsonx.ParseExactJSONInt64(tv)
		return err == nil
	}
	return false
}

func validateEmptyObjectParams(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("params must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	for k, v := range fields {
		if k != "_meta" {
			return errors.New("unexpected parameter")
		}
		if err := validateMetaObject(v); err != nil {
			return err
		}
	}
	return nil
}

func validateToolsListParams(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("params must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	for k, v := range fields {
		switch k {
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return err
			}
		case "cursor":
			s, err := decodeString(v, "cursor")
			if err != nil {
				return errors.New("cursor must be a string")
			}
			if s != "" {
				return errors.New("invalid cursor: tools/list does not support pagination")
			}
		default:
			return errors.New("unexpected parameter")
		}
	}
	return nil
}

func validateClientCapabilities(raw json.RawMessage) error {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("capabilities must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return err
	}
	if rawRoots, ok := fields["roots"]; ok {
		tr := trimJSONWhitespace(rawRoots)
		if len(tr) == 0 || tr[0] != '{' {
			return errors.New("capabilities.roots must be a JSON object")
		}
		rootsFields, err := parseObjectNoDuplicateKeys(tr)
		if err != nil {
			return fmt.Errorf("capabilities.roots: %w", err)
		}
		if rawLC, okLC := rootsFields["listChanged"]; okLC {
			tlc := trimJSONWhitespace(rawLC)
			if !bytes.Equal(tlc, []byte("true")) && !bytes.Equal(tlc, []byte("false")) {
				return errors.New("capabilities.roots.listChanged must be a boolean")
			}
		}
	}
	for _, key := range []string{"sampling", "elicitation", "experimental"} {
		if rawVal, ok := fields[key]; ok {
			tv := trimJSONWhitespace(rawVal)
			if len(tv) == 0 || tv[0] != '{' {
				return fmt.Errorf("capabilities.%s must be a JSON object", key)
			}
		}
	}
	return nil
}

func handleInitialize(id json.RawMessage, version string, rawParams json.RawMessage, hasParams bool) (rpcResponse, bool) {
	if !hasParams {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: params object is required"}}, false
	}
	trimmed := trimJSONWhitespace(rawParams)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: expected JSON object"}}, false
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
	}
	if rawMeta, ok := fields["_meta"]; ok {
		if err := validateMetaObject(rawMeta); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
		}
	}
	rawProto, okProto := fields["protocolVersion"]
	if !okProto {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: protocolVersion must be a non-empty string"}}, false
	}
	protoReq, err := decodeString(rawProto, "protocolVersion")
	if err != nil || strings.TrimSpace(protoReq) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: protocolVersion must be a non-empty string"}}, false
	}
	rawCaps, okCaps := fields["capabilities"]
	if !okCaps {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: capabilities must be a JSON object"}}, false
	}
	if err := validateClientCapabilities(rawCaps); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: " + err.Error()}}, false
	}
	rawClient, okClient := fields["clientInfo"]
	trimmedClient := trimJSONWhitespace(rawClient)
	if !okClient || len(trimmedClient) == 0 || trimmedClient[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo must be a JSON object"}}, false
	}
	clientFields, err := parseObjectNoDuplicateKeys(trimmedClient)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo: " + err.Error()}}, false
	}
	rn, okN := clientFields["name"]
	if !okN {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.name must be a non-empty string"}}, false
	}
	clientName, err := decodeString(rn, "clientInfo.name")
	if err != nil || strings.TrimSpace(clientName) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.name must be a non-empty string"}}, false
	}
	rv, okV := clientFields["version"]
	if !okV {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.version must be a non-empty string"}}, false
	}
	clientVer, err := decodeString(rv, "clientInfo.version")
	if err != nil || strings.TrimSpace(clientVer) == "" {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid initialize params: clientInfo.version must be a non-empty string"}}, false
	}
	proto := defaultProtocolVersion
	if supportedProtocolVersions[protoReq] {
		proto = protoReq
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]any{
			"protocolVersion": proto,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "montes-cli", "version": version},
		},
	}, true
}

// toolSpec couples a tool's schema with its handler, so the two cannot drift apart.
type toolSpec struct {
	name        string
	description string
	properties  map[string]any
	call        func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error)
}

func textProp(description string) map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "maxLength": iepnb.MaxTextRunes, "description": description + " Matched as a substring, ignoring case and accents."}
}

func enumProp(description string, values []string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": description}
}

func stringProp(description string) map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "maxLength": 64, "description": description}
}

// withPaging adds the properties every search shares.
func withPaging(codeHelp string, props map[string]any) map[string]any {
	props["code"] = map[string]any{"type": "string", "minLength": 1, "maxLength": iepnb.MaxCodeBytes, "description": codeHelp + " Returns a not_found tool error when no record has it."}
	props["lat"] = map[string]any{"type": "number", "minimum": 26, "maximum": 45, "description": "WGS 84 latitude of a point filter. Requires lon."}
	props["lon"] = map[string]any{"type": "number", "minimum": -20, "maximum": 6, "description": "WGS 84 longitude of a point filter. Requires lat."}
	props["radius_m"] = map[string]any{"type": "integer", "minimum": 1, "maximum": iepnb.MaxRadiusM, "description": fmt.Sprintf("Point filter radius in meters (default %d). Matching uses bounding-box overlap, so some records may lie outside the radius.", iepnb.DefaultRadiusM)}
	props["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": iepnb.MaxLimit, "description": fmt.Sprintf("Page size (default %d).", iepnb.DefaultLimit)}
	props["offset"] = map[string]any{"type": "integer", "minimum": 0, "maximum": iepnb.MaxOffset, "description": "Records to skip (default 0). Use next_offset from the previous page."}
	return props
}

const provinceHelp = "Spanish province name or two-digit INE code, such as Madrid or 28. Island names also work; only the forest layer can narrow to one island."

var toolSpecs = []toolSpec{
	{
		name:        "montes_search_forests",
		description: "Search Spanish forest properties, including the public-utility catalogue (MUP), from IEPNB/MITECO. Returns attributes only, without geometries. An absent flag or area means not recorded.",
		properties: withPaging("Exact catalogue code (such as UPES1200039), which several properties can share, or property_id, which is unique.", map[string]any{
			"name":           textProp("Forest name."),
			"owner":          textProp("Owner name, such as a town council."),
			"ownership":      enumProp("Ownership class.", iepnb.OwnershipValues()),
			"province":       stringProp(provinceHelp),
			"public_utility": map[string]any{"type": "boolean", "description": "Set to true to return only public-utility forests (MUP). false applies no filter."},
		}),
		call: func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error) {
			q := iepnb.ForestQuery{Page: args.page(), Name: args.text("name"), Owner: args.text("owner"), Ownership: args.text("ownership"), Province: args.text("province"), PublicUtility: args.boolean("public_utility")}
			if err := args.err(); err != nil {
				return nil, err
			}
			return client.Forests(ctx, q)
		},
	},
	{
		name:        "montes_search_vias_pecuarias",
		description: "Search Spanish drove roads (vías pecuarias) of the general network (RGVP) from IEPNB/MITECO: type, legal status, length, and municipality. Covers 37 of 50 provinces.",
		properties: withPaging("Exact drove-road code, such as 47186010107.", map[string]any{
			"name":         textProp("Drove-road name."),
			"type":         enumProp("Drove-road type.", iepnb.ViaTypeValues()),
			"status":       enumProp("Current legal status. Each record has one status: a demarcated road is not also listed as classified.", iepnb.ViaStatusValues()),
			"province":     stringProp(provinceHelp),
			"municipality": map[string]any{"type": "string", "pattern": "^[0-9]{4,5}$", "description": "Five-digit INE municipality code, such as 47186."},
		}),
		call: func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error) {
			q := iepnb.ViaQuery{Page: args.page(), Name: args.text("name"), Type: args.text("type"), Status: args.text("status"), Province: args.text("province"), Municipality: args.text("municipality")}
			if err := args.err(); err != nil {
				return nil, err
			}
			return client.Vias(ctx, q)
		},
	},
	{
		name:        "montes_search_wetlands",
		description: "Search the Spanish Wetland Inventory (IEZH) from IEPNB/MITECO. Each record is a wetland or one of its subunits. Covers 10 of 17 autonomous communities.",
		properties: withPaging("Exact inventory code, such as IH120006.", map[string]any{
			"name":   textProp("Wetland or subunit name."),
			"region": stringProp("Autonomous community name, such as Andalucía."),
		}),
		call: func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error) {
			q := iepnb.WetlandQuery{Page: args.page(), Name: args.text("name"), Region: args.text("region")}
			if err := args.err(); err != nil {
				return nil, err
			}
			return client.Wetlands(ctx, q)
		},
	},
	{
		name:        "montes_search_designations",
		description: "Search international designations in Spain from IEPNB/MITECO: Ramsar wetlands, UNESCO biosphere reserves (mab), and UNESCO geoparks. Red Natura 2000 and protected natural areas are out of scope.",
		properties: withPaging("Exact site code, national code, or site id, such as 1255_RAMSAR.", map[string]any{
			"name":   textProp("Site name."),
			"type":   enumProp("Designation type. Omit to search all three.", iepnb.DesignationTypeValues()),
			"region": stringProp("Autonomous community name, such as Canarias."),
		}),
		call: func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error) {
			q := iepnb.DesignationQuery{Page: args.page(), Name: args.text("name"), Type: args.text("type"), Region: args.text("region")}
			if err := args.err(); err != nil {
				return nil, err
			}
			return client.Designations(ctx, q)
		},
	},
	{
		name:        "montes_search_inventory",
		description: "Search processed plots of the Fourth National Forest Inventory (IFN4) from IEPNB/MITECO: species codes, volume, biomass, and carbon per hectare. Has no Andalusian provinces. " + iepnb.InventoryUnitsNote,
		properties: withPaging("Exact plot code province-estadillo-class-subclass, such as 28-0003-A-1.", map[string]any{
			"province":     stringProp(provinceHelp),
			"municipality": map[string]any{"type": "string", "pattern": "^[0-9]{4,5}$", "description": "Five-digit INE municipality code, such as 28018."},
			"species":      map[string]any{"type": "string", "pattern": "^[0-9]{1,3}$", "description": "Numeric IFN tree species code, such as 21. Matches any of the plot's three main species."},
		}),
		call: func(ctx context.Context, client *iepnb.Client, args toolArgs) (any, error) {
			q := iepnb.InventoryQuery{Page: args.page(), Province: args.text("province"), Municipality: args.text("municipality"), Species: args.text("species")}
			if err := args.err(); err != nil {
				return nil, err
			}
			return client.Inventory(ctx, q)
		},
	},
}

func listTools() []toolDefinition {
	out := make([]toolDefinition, len(toolSpecs))
	for i, spec := range toolSpecs {
		out[i] = toolDefinition{
			Name:        spec.name,
			Description: spec.description,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           spec.properties,
			},
			Annotations: toolAnnotations{ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
		}
	}
	return out
}

// toolArgs decodes arguments and keeps the first error, so that a handler can read every
// argument and check once before any network I/O.
type toolArgs struct {
	raw   map[string]json.RawMessage
	first *error
}

func (a toolArgs) err() error { return *a.first }

func (a toolArgs) fail(err error) {
	if *a.first == nil {
		*a.first = &iepnb.ValidationError{Message: err.Error()}
	}
}

func (a toolArgs) text(name string) string {
	raw, ok := a.raw[name]
	if !ok {
		return ""
	}
	s, err := decodeString(raw, name)
	if err == nil && s == "" {
		err = fmt.Errorf("argument %q must not be empty", name)
	}
	if err != nil {
		a.fail(err)
	}
	return s
}

func (a toolArgs) boolean(name string) bool {
	raw, ok := a.raw[name]
	if !ok {
		return false
	}
	switch string(trimJSONWhitespace(raw)) {
	case "true":
		return true
	case "false":
	default:
		a.fail(fmt.Errorf("argument %q must be a boolean", name))
	}
	return false
}

func (a toolArgs) integer(name string, def, minVal, maxVal int) int {
	raw, ok := a.raw[name]
	if !ok {
		return def
	}
	n, err := decodeIntegral(raw, name, minVal, maxVal)
	if err != nil {
		a.fail(err)
	}
	return n
}

func (a toolArgs) page() iepnb.Page {
	pg := iepnb.Page{
		Code:   a.text("code"),
		Limit:  a.integer("limit", iepnb.DefaultLimit, 1, iepnb.MaxLimit),
		Offset: a.integer("offset", 0, 0, iepnb.MaxOffset),
	}
	radius := a.integer("radius_m", iepnb.DefaultRadiusM, 1, iepnb.MaxRadiusM)
	lat, hasLat := a.raw["lat"]
	lon, hasLon := a.raw["lon"]
	_, hasRadius := a.raw["radius_m"]
	switch {
	case hasLat != hasLon:
		a.fail(errors.New("lat and lon must be given together"))
	case hasRadius && !hasLat:
		a.fail(errors.New("radius_m requires lat and lon"))
	case hasLat && a.err() == nil:
		// The raw number tokens are validated exactly. A JSON string is not a number token.
		near, err := iepnb.ParseNear(string(trimJSONWhitespace(lat)), string(trimJSONWhitespace(lon)), radius)
		if err != nil {
			a.fail(err)
		}
		pg.Near = near
	}
	return pg
}

func parseStrictArgs(raw json.RawMessage, allowed map[string]any) (map[string]json.RawMessage, error) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	if trimmed[0] != '{' {
		return nil, errors.New("arguments must be a JSON object")
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return nil, err
	}
	for k, v := range fields {
		if _, ok := allowed[k]; !ok {
			return nil, errors.New("unknown argument")
		}
		if bytes.Equal(trimJSONWhitespace(v), []byte("null")) {
			return nil, fmt.Errorf("argument %q must not be null", k)
		}
	}
	return fields, nil
}

func decodeString(raw json.RawMessage, name string) (string, error) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("argument %q must be a string", name)
	}
	if jsonx.HasUnpairedSurrogateEscape(trimmed) {
		return "", fmt.Errorf("argument %q contains an unpaired UTF-16 surrogate escape", name)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("argument %q must be a string", name)
	}
	return s, nil
}

func decodeIntegral(raw json.RawMessage, name string, minVal, maxVal int) (int, error) {
	trimmed := trimJSONWhitespace(raw)
	n, err := jsonx.ParseExactJSONInt64(trimmed)
	if err != nil {
		return 0, fmt.Errorf("argument %q must be an integer", name)
	}
	if n < int64(minVal) || n > int64(maxVal) {
		return 0, fmt.Errorf("argument %q must be an integer between %d and %d", name, minVal, maxVal)
	}
	return int(n), nil
}

func invalidParamsError(id json.RawMessage, msg string) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: boundErrorMessage("invalid arguments: " + msg)}}
}

type boundedRawBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedRawBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errFrameTooLarge
	}
	return b.buf.Write(p)
}

// toolJSONResponse encodes tool results as compact JSON inside content[0].text with bounded
// intermediate buffering so oversized payloads abort immediately at maxResponseBytes.
func toolJSONResponse(id json.RawMessage, payload any, isError bool, maxBytes int) rpcResponse {
	if maxBytes <= 0 {
		maxBytes = maxResponseFrameBytes
	}
	bb := &boundedRawBuffer{limit: maxBytes}
	enc := json.NewEncoder(bb)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		if errors.Is(err, errFrameTooLarge) {
			return toolJSONResponse(id, map[string]any{
				"error": map[string]any{
					"code":    "response_too_large",
					"message": fmt.Sprintf("response exceeded %d-byte output limit; retry with a narrower filter or smaller range", maxBytes),
				},
			}, true, maxBytes)
		}
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32603, Message: "failed to encode tool response"}}
	}
	text := strings.TrimSuffix(bb.buf.String(), "\n")
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: toolCallResult{
			Content: []toolContent{{Type: "text", Text: text}},
			IsError: isError,
		},
	}
}

func mapDomainError(id json.RawMessage, err error, maxBytes int) rpcResponse {
	var valErr *iepnb.ValidationError
	if errors.As(err, &valErr) {
		return invalidParamsError(id, valErr.Message)
	}
	var nfErr *iepnb.NotFoundError
	if errors.As(err, &nfErr) {
		return toolJSONResponse(id, map[string]any{
			"error": map[string]any{
				"code":    "not_found",
				"message": safe.BoundRedacted(nfErr.Message, 512),
			},
		}, true, maxBytes)
	}
	var upErr *iepnb.UpstreamError
	if errors.As(err, &upErr) {
		code := "upstream_error"
		if upErr.Blocked {
			code = "rate_limited"
		}
		errObj := map[string]any{
			"code":    code,
			"message": safe.BoundRedacted(upErr.Message, 512),
		}
		if upErr.StatusCode > 0 {
			errObj["status_code"] = upErr.StatusCode
		}
		if upErr.RetryAfter != "" {
			errObj["retry_after"] = safe.BoundRedacted(upErr.RetryAfter, 64)
		}
		return toolJSONResponse(id, map[string]any{"error": errObj}, true, maxBytes)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return toolJSONResponse(id, map[string]any{
			"error": map[string]any{
				"code":    "timeout",
				"message": "request timed out",
			},
		}, true, maxBytes)
	}
	return toolJSONResponse(id, map[string]any{
		"error": map[string]any{
			"code":    "internal_error",
			"message": safe.BoundRedacted(err.Error(), 512),
		},
	}, true, maxBytes)
}

func handleToolCall(ctx context.Context, client *iepnb.Client, id json.RawMessage, rawParams json.RawMessage, maxBytes int) rpcResponse {
	trimmed := trimJSONWhitespace(rawParams)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: expected JSON object"}}
	}
	topFields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()}}
	}
	var (
		name    string
		rawArgs json.RawMessage
		hasName bool
		hasArgs bool
	)
	for k, v := range topFields {
		switch k {
		case "name":
			s, err := decodeString(v, "name")
			if err != nil || strings.TrimSpace(s) == "" || !utf8.ValidString(s) {
				return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: name must be a non-empty string"}}
			}
			name, hasName = s, true
		case "arguments":
			rawArgs, hasArgs = v, true
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()}}
			}
		default:
			return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: unexpected parameter"}}
		}
	}
	if !hasName {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: name is required"}}
	}
	if !hasArgs {
		rawArgs = json.RawMessage(`{}`)
	}
	if trimmedArgs := trimJSONWhitespace(rawArgs); len(trimmedArgs) == 0 || trimmedArgs[0] != '{' {
		return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: arguments must be a JSON object"}}
	}
	for _, spec := range toolSpecs {
		if spec.name == name {
			return callTool(ctx, client, spec, id, rawArgs, maxBytes)
		}
	}
	return rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: -32602, Message: "invalid tools/call params: unknown tool"}}
}

func callTool(ctx context.Context, client *iepnb.Client, spec toolSpec, id json.RawMessage, rawArgs json.RawMessage, maxBytes int) rpcResponse {
	args, err := parseStrictArgs(rawArgs, spec.properties)
	if err != nil {
		return invalidParamsError(id, err.Error())
	}
	res, err := spec.call(ctx, client, toolArgs{raw: args, first: new(error)})
	if err != nil {
		return mapDomainError(id, err, maxBytes)
	}
	return toolJSONResponse(id, res, false, maxBytes)
}

func parseCancelledNotificationParams(raw json.RawMessage) (string, bool) {
	trimmed := trimJSONWhitespace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", false
	}
	fields, err := parseObjectNoDuplicateKeys(trimmed)
	if err != nil {
		return "", false
	}
	var reqIDRaw json.RawMessage
	var hasReqID bool
	for k, v := range fields {
		switch k {
		case "requestId":
			reqIDRaw = v
			hasReqID = true
		case "reason":
			if _, err := decodeString(v, "reason"); err != nil {
				return "", false
			}
		case "_meta":
			if err := validateMetaObject(v); err != nil {
				return "", false
			}
		default:
			return "", false
		}
	}
	if !hasReqID {
		return "", false
	}
	return canonicalRequestID(reqIDRaw)
}
