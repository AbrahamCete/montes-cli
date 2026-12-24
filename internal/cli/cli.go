package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AbrahamCete/montes-cli/internal/iepnb"
	"github.com/AbrahamCete/montes-cli/internal/safe"
)

const defaultCommandTimeout = iepnb.DefaultTimeout

// App encapsulates CLI dependencies for testable execution.
type App struct {
	Version string
	Client  *iepnb.Client
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	RunMCP  func(ctx context.Context, client *iepnb.Client, in io.Reader, out io.Writer) error
}

// Run executes the CLI command and returns a stable exit code (0/1/2/3).
func (a *App) Run(ctx context.Context, args []string) int {
	if a.Client == nil {
		a.Client = iepnb.NewClient()
	}
	if a.Version == "" {
		a.Version = "dev"
	}
	if len(args) == 0 {
		if err := writeBytesContext(ctx, a.Stdout, []byte(usageText)); err != nil {
			return writeError(ctx, a.Stderr, false, err)
		}
		return ExitOK
	}
	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "-h", "--help":
		if len(rest) > 0 {
			return writeError(ctx, a.Stderr, EffectiveHumanFlag(rest), &iepnb.ValidationError{Message: fmt.Sprintf("unexpected argument for %s", cmd)})
		}
		if err := writeBytesContext(ctx, a.Stdout, []byte(usageText)); err != nil {
			return writeError(ctx, a.Stderr, false, err)
		}
		return ExitOK
	case "help":
		return a.runHelp(ctx, rest)
	case "version", "--version":
		return a.runVersion(ctx, rest)
	case "forests":
		return a.runForests(ctx, rest)
	case "vias":
		return a.runVias(ctx, rest)
	case "wetlands":
		return a.runWetlands(ctx, rest)
	case "designations":
		return a.runDesignations(ctx, rest)
	case "inventory":
		return a.runInventory(ctx, rest)
	case "layers":
		return a.runLayers(ctx, rest)
	case "mcp":
		return a.runMCP(ctx, rest)
	default:
		return writeError(ctx, a.Stderr, EffectiveHumanFlag(args), &iepnb.ValidationError{Message: fmt.Sprintf("unknown command %s (run 'montes help' for usage)", safe.QuoteInput(cmd))})
	}
}

func (a *App) runHelp(ctx context.Context, args []string) int {
	if len(args) == 0 {
		if err := writeBytesContext(ctx, a.Stdout, []byte(usageText)); err != nil {
			return writeError(ctx, a.Stderr, false, err)
		}
		return ExitOK
	}
	if len(args) > 1 {
		return writeError(ctx, a.Stderr, EffectiveHumanFlag(args), &iepnb.ValidationError{Message: "help accepts at most one command name"})
	}
	if strings.HasPrefix(args[0], "-") {
		return writeError(ctx, a.Stderr, EffectiveHumanFlag(args), &iepnb.ValidationError{Message: fmt.Sprintf("unknown flag %s for help", safe.QuoteInput(args[0]))})
	}
	text, ok := commandHelpText(args[0])
	if !ok {
		return writeError(ctx, a.Stderr, false, &iepnb.ValidationError{Message: fmt.Sprintf("unknown help topic %s", safe.QuoteInput(args[0]))})
	}
	if err := writeBytesContext(ctx, a.Stdout, []byte(text)); err != nil {
		return writeError(ctx, a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runVersion(ctx context.Context, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("version")
	var human bool
	fs.BoolVar(&human, "human", false, "human-readable output")
	pos, err := parseFlags(fs, args, map[string]bool{"--human": true, "-human": true}, nil)
	if err != nil {
		return writeError(ctx, a.Stderr, humanHint, err)
	}
	if len(pos) > 0 {
		return writeError(ctx, a.Stderr, human, &iepnb.ValidationError{Message: "unexpected positional argument for version"})
	}
	if human {
		if err := writeBytesContext(ctx, a.Stdout, []byte(fmt.Sprintf("montes-cli %s\n", sanitizeText(a.Version)))); err != nil {
			return writeError(ctx, a.Stderr, true, err)
		}
		return ExitOK
	}
	if err := writeJSON(ctx, a.Stdout, map[string]string{"name": "montes-cli", "version": a.Version}); err != nil {
		return writeError(ctx, a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runMCP(ctx context.Context, args []string) int {
	if len(args) > 0 {
		return writeError(ctx, a.Stderr, EffectiveHumanFlag(args), &iepnb.ValidationError{Message: "mcp does not accept arguments"})
	}
	if a.RunMCP == nil {
		return writeError(ctx, a.Stderr, false, fmt.Errorf("MCP server runner is not configured"))
	}
	if err := a.RunMCP(ctx, a.Client, a.Stdin, a.Stdout); err != nil {
		return writeError(ctx, a.Stderr, false, err)
	}
	return ExitOK
}

func (a *App) runLayers(ctx context.Context, args []string) int {
	humanHint := EffectiveHumanFlag(args)
	fs := newFlagSet("layers")
	var human bool
	fs.BoolVar(&human, "human", false, "human-readable output")
	pos, err := parseFlags(fs, args, map[string]bool{"--human": true, "-human": true}, nil)
	if err != nil {
		return writeError(ctx, a.Stderr, humanHint, err)
	}
	if len(pos) > 0 {
		return writeError(ctx, a.Stderr, human, &iepnb.ValidationError{Message: "layers does not accept positional arguments"})
	}
	catalog := a.Client.Layers()
	if human {
		err = renderLayersHuman(ctx, a.Stdout, catalog)
	} else {
		err = writeJSON(ctx, a.Stdout, catalog)
	}
	if err != nil {
		return writeError(ctx, a.Stderr, human, err)
	}
	return ExitOK
}

func (a *App) runForests(ctx context.Context, args []string) int {
	var q iepnb.ForestQuery
	s := newSearchFlags("forests", &q.Page)
	s.text("name", &q.Name)
	s.text("owner", &q.Owner)
	s.text("ownership", &q.Ownership)
	s.text("province", &q.Province)
	s.boolean("mup", &q.PublicUtility)
	return runSearch(ctx, a, s, args, forestLines, func(ctx context.Context) (*iepnb.Result[iepnb.Forest], error) {
		return a.Client.Forests(ctx, q)
	})
}

func (a *App) runVias(ctx context.Context, args []string) int {
	var q iepnb.ViaQuery
	s := newSearchFlags("vias", &q.Page)
	s.text("name", &q.Name)
	s.text("type", &q.Type)
	s.text("status", &q.Status)
	s.text("province", &q.Province)
	s.text("municipality", &q.Municipality)
	return runSearch(ctx, a, s, args, viaLines, func(ctx context.Context) (*iepnb.Result[iepnb.Via], error) {
		return a.Client.Vias(ctx, q)
	})
}

func (a *App) runWetlands(ctx context.Context, args []string) int {
	var q iepnb.WetlandQuery
	s := newSearchFlags("wetlands", &q.Page)
	s.text("name", &q.Name)
	s.text("region", &q.Region)
	return runSearch(ctx, a, s, args, wetlandLines, func(ctx context.Context) (*iepnb.Result[iepnb.Wetland], error) {
		return a.Client.Wetlands(ctx, q)
	})
}

func (a *App) runDesignations(ctx context.Context, args []string) int {
	var q iepnb.DesignationQuery
	s := newSearchFlags("designations", &q.Page)
	s.text("name", &q.Name)
	s.text("type", &q.Type)
	s.text("region", &q.Region)
	return runSearch(ctx, a, s, args, designationLines, func(ctx context.Context) (*iepnb.Result[iepnb.Designation], error) {
		return a.Client.Designations(ctx, q)
	})
}

func (a *App) runInventory(ctx context.Context, args []string) int {
	var q iepnb.InventoryQuery
	s := newSearchFlags("inventory", &q.Page)
	s.text("province", &q.Province)
	s.text("municipality", &q.Municipality)
	s.text("species", &q.Species)
	return runSearch(ctx, a, s, args, plotLines, func(ctx context.Context) (*iepnb.Result[iepnb.Plot], error) {
		return a.Client.Inventory(ctx, q)
	})
}

// searchFlags declares the flags shared by every search command.
type searchFlags struct {
	fs                              *flag.FlagSet
	page                            *iepnb.Page
	lat, lon, radius, limit, offset string
	human                           bool
	timeout                         time.Duration
	valFlags, boolFlags             map[string]bool
}

func newSearchFlags(name string, page *iepnb.Page) *searchFlags {
	s := &searchFlags{fs: newFlagSet(name), page: page, valFlags: map[string]bool{}, boolFlags: map[string]bool{}}
	s.text("code", &page.Code)
	s.text("lat", &s.lat)
	s.text("lon", &s.lon)
	s.text("radius-m", &s.radius)
	s.text("limit", &s.limit)
	s.text("offset", &s.offset)
	s.boolean("human", &s.human)
	s.fs.DurationVar(&s.timeout, "timeout", defaultCommandTimeout, "")
	s.accept(s.valFlags, "timeout")
	return s
}

func (s *searchFlags) accept(set map[string]bool, name string) {
	set["--"+name], set["-"+name] = true, true
}

func (s *searchFlags) text(name string, dst *string) {
	s.fs.StringVar(dst, name, "", "")
	s.accept(s.valFlags, name)
}

func (s *searchFlags) boolean(name string, dst *bool) {
	s.fs.BoolVar(dst, name, false, "")
	s.accept(s.boolFlags, name)
}

func (s *searchFlags) parse(args []string) error {
	pos, err := parseFlags(s.fs, args, s.boolFlags, s.valFlags)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return &iepnb.ValidationError{Message: fmt.Sprintf("%s does not accept positional arguments (run 'montes help %s')", s.fs.Name(), s.fs.Name())}
	}
	if s.timeout <= 0 {
		return &iepnb.ValidationError{Message: "--timeout must be greater than 0"}
	}
	integer := func(raw, name string, def, lo, hi int) (int, error) {
		if raw == "" {
			return def, nil
		}
		n, err := parseStrictBase10Int(raw, name)
		if err == nil && (n < lo || n > hi) {
			err = &iepnb.ValidationError{Message: fmt.Sprintf("--%s must be between %d and %d", name, lo, hi)}
		}
		return n, err
	}
	if s.page.Limit, err = integer(s.limit, "limit", iepnb.DefaultLimit, 1, iepnb.MaxLimit); err != nil {
		return err
	}
	if s.page.Offset, err = integer(s.offset, "offset", 0, 0, iepnb.MaxOffset); err != nil {
		return err
	}
	radius, err := integer(s.radius, "radius-m", iepnb.DefaultRadiusM, 1, iepnb.MaxRadiusM)
	if err != nil {
		return err
	}
	if (s.lat == "") != (s.lon == "") {
		return &iepnb.ValidationError{Message: "--lat and --lon must be given together"}
	}
	if s.lat == "" {
		if s.radius != "" {
			return &iepnb.ValidationError{Message: "--radius-m requires --lat and --lon"}
		}
		return nil
	}
	s.page.Near, err = iepnb.ParseNear(s.lat, s.lon, radius)
	return err
}

func runSearch[T any](ctx context.Context, a *App, s *searchFlags, args []string, lines func(T) []string, query func(context.Context) (*iepnb.Result[T], error)) int {
	if err := s.parse(args); err != nil {
		return writeError(ctx, a.Stderr, EffectiveHumanFlag(args), err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	res, err := query(reqCtx)
	if err == nil {
		if s.human {
			err = renderResultHuman(reqCtx, a.Stdout, res, lines)
		} else {
			err = writeJSON(reqCtx, a.Stdout, res)
		}
	}
	if err != nil {
		return writeError(ctx, a.Stderr, s.human, err)
	}
	return ExitOK
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseStrictBase10Int(raw, flagName string) (int, error) {
	if safe.HasInvalidInput(raw) {
		return 0, &iepnb.ValidationError{Message: fmt.Sprintf("invalid --%s: contains invalid UTF-8, control, or BiDi characters", flagName)}
	}
	if raw == "" {
		return 0, &iepnb.ValidationError{Message: fmt.Sprintf("--%s must not be empty", flagName)}
	}
	start := 0
	if raw[0] == '-' {
		start = 1
		if len(raw) == 1 {
			return 0, &iepnb.ValidationError{Message: fmt.Sprintf("invalid --%s: expected base-10 integer", flagName)}
		}
	}
	digits := raw[start:]
	if len(digits) > 1 && digits[0] == '0' {
		return 0, &iepnb.ValidationError{Message: fmt.Sprintf("invalid --%s: leading zeros are not allowed (base-10 integer expected)", flagName)}
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, &iepnb.ValidationError{Message: fmt.Sprintf("invalid --%s: expected base-10 integer", flagName)}
		}
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, &iepnb.ValidationError{Message: fmt.Sprintf("invalid --%s: integer out of range", flagName)}
	}
	return v, nil
}

// EffectiveHumanFlag mirrors Go's bool flag parsing (strconv.ParseBool, respecting "--").
func EffectiveHumanFlag(args []string) bool {
	human := false
	for _, tok := range args {
		if tok == "--" {
			break
		}
		if tok == "--human" || tok == "-human" {
			human = true
			continue
		}
		if strings.HasPrefix(tok, "--human=") || strings.HasPrefix(tok, "-human=") {
			idx := strings.IndexByte(tok, '=')
			if v, err := strconv.ParseBool(tok[idx+1:]); err == nil {
				human = v
			}
		}
	}
	return human
}

// isNegativeNumber lets coordinates such as "--lon -3.7" be written without "=".
func isNegativeNumber(tok string) bool {
	return len(tok) > 1 && tok[0] == '-' && tok[1] >= '0' && tok[1] <= '9'
}

func canonicalFlagName(tok string) string {
	return "--" + strings.TrimLeft(tok, "-")
}

func validateFlagValue(canon, val string) error {
	if !utf8.ValidString(val) {
		return &iepnb.ValidationError{Message: fmt.Sprintf("%s contains invalid UTF-8", canon)}
	}
	if safe.HasInvalidInput(val) {
		return &iepnb.ValidationError{Message: fmt.Sprintf("%s contains control or BiDi characters", canon)}
	}
	if safe.IsEffectivelyEmpty(val) {
		return &iepnb.ValidationError{Message: fmt.Sprintf("%s must not be empty", canon)}
	}
	return nil
}

func parseFlags(fs *flag.FlagSet, args []string, boolFlags, valFlags map[string]bool) ([]string, error) {
	var flagArgs []string
	var posArgs []string
	seenFlags := map[string]bool{}

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			posArgs = append(posArgs, tok)
			continue
		}
		if tok == "-h" || tok == "--help" {
			return nil, &iepnb.ValidationError{Message: fmt.Sprintf("run 'montes help %s' for command usage", fs.Name())}
		}
		if eq := strings.IndexByte(tok, '='); eq >= 0 {
			name := tok[:eq]
			val := tok[eq+1:]
			canon := canonicalFlagName(name)
			if valFlags[name] {
				if seenFlags[canon] {
					return nil, &iepnb.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
				}
				seenFlags[canon] = true
				if err := validateFlagValue(canon, val); err != nil {
					return nil, err
				}
				flagArgs = append(flagArgs, tok)
				continue
			}
			if boolFlags[name] {
				if seenFlags[canon] {
					return nil, &iepnb.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
				}
				seenFlags[canon] = true
				if _, err := strconv.ParseBool(val); err != nil {
					return nil, &iepnb.ValidationError{Message: fmt.Sprintf("invalid boolean value for %s", canon)}
				}
				flagArgs = append(flagArgs, tok)
				continue
			}
			return nil, &iepnb.ValidationError{Message: fmt.Sprintf("unknown flag %s", safe.QuoteInput(name))}
		}
		if boolFlags[tok] {
			canon := canonicalFlagName(tok)
			if seenFlags[canon] {
				return nil, &iepnb.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
			}
			seenFlags[canon] = true
			flagArgs = append(flagArgs, tok)
			continue
		}
		if valFlags[tok] {
			canon := canonicalFlagName(tok)
			if seenFlags[canon] {
				return nil, &iepnb.ValidationError{Message: fmt.Sprintf("duplicate flag %s", canon)}
			}
			seenFlags[canon] = true
			if i+1 >= len(args) {
				return nil, &iepnb.ValidationError{Message: fmt.Sprintf("flag %s requires a value", tok)}
			}
			next := args[i+1]
			if next == "--" || (strings.HasPrefix(next, "-") && next != "-" && !isNegativeNumber(next)) {
				return nil, &iepnb.ValidationError{Message: fmt.Sprintf("flag %s requires a value (use %s=<value> for a literal leading dash)", tok, tok)}
			}
			if err := validateFlagValue(canon, next); err != nil {
				return nil, err
			}
			flagArgs = append(flagArgs, tok, next)
			i++
			continue
		}
		return nil, &iepnb.ValidationError{Message: fmt.Sprintf("unknown flag %s", safe.QuoteInput(tok))}
	}

	if err := fs.Parse(flagArgs); err != nil {
		return nil, &iepnb.ValidationError{Message: err.Error()}
	}
	posArgs = append(posArgs, fs.Args()...)
	return posArgs, nil
}

const usageText = `montes — Spanish forests, drove roads, wetlands, and forest inventory (IEPNB / MITECO)

Usage:
  montes <command> [flags]

Commands:
  forests            Search forest properties and the public-utility catalogue (MUP)
  vias               Search drove roads (vías pecuarias)
  wetlands           Search the Spanish Wetland Inventory (IEZH)
  designations       Search Ramsar sites, biosphere reserves (MAB), and geoparks
  inventory          Search Fourth National Forest Inventory plots (IFN4)
  layers             List the supported layers and their coverage (offline)
  mcp                Run the read-only MCP server over stdio
  version            Print the version
  help [command]     Show general or per-command help (plain text)

Flags for every search command:
  --code <code>      Exact code; exits with code 3 when no record has it. Several records
                     can share one code (see 'montes help forests')
  --lat <deg>        WGS 84 latitude of a point filter, 26 to 45 (requires --lon)
  --lon <deg>        WGS 84 longitude of a point filter, -20 to 6 (requires --lat)
  --radius-m <n>     Point filter radius in meters, 1 to 50000 (default 1000)
  --limit <n>        Page size, 1 to 200 (default 20)
  --offset <n>       Records to skip (default 0); use next_offset for the next page
  --human            Terminal-safe text with source attribution (default: JSON)
  --timeout <dur>    Deadline for the whole command (default 30s)

Text filters match a substring and ignore case and accents. Point filters match by
bounding-box overlap, so some records may lie outside the radius.

Environment:
  MONTES_BASE_URL    Loopback-only override for local testing (http://localhost:<port>,
                     127.0.0.1, or [::1]). Blank or non-loopback values exit with code 2.

Data source:
  IEPNB / MITECO, CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)
  Legal notice: https://iepnb.gob.es/aviso-legal

Exit codes:
  0  Success, including a search with no matches
  1  Upstream, network, rate-limit (403/429), malformed response, or output error
  2  Invalid command, flag, filter, or MONTES_BASE_URL
  3  No record has the requested --code
`

const sharedFlagsHelp = `
Also accepts --code, --lat, --lon, --radius-m, --limit, --offset, --human, and --timeout
(see 'montes help').
`

var commandHelp = map[string]string{
	"forests": `Usage: montes forests [filters]
Search forest properties. All filters are optional and combine with AND.

  --name <text>        Forest name contains this text
  --owner <text>       Owner name contains this text
  --ownership <class>  ` + strings.Join(iepnb.OwnershipValues(), " | ") + `
  --province <name>    Province name or two-digit INE code
  --mup                Only public-utility forests (Montes de Utilidad Pública)

Catalogue codes can repeat across properties, so --code may return several records. It also
accepts a property_id, which is unique.

An absent flag or area in the output means "not recorded".
` + sharedFlagsHelp + `
Example: montes forests --province Madrid --mup --owner rascafria
`,
	"vias": `Usage: montes vias [filters]
Search drove roads. All filters are optional and combine with AND.

  --name <text>          Drove-road name contains this text
  --type <type>          ` + strings.Join(iepnb.ViaTypeValues(), " | ") + `
  --status <status>      ` + strings.Join(iepnb.ViaStatusValues(), " | ") + `
  --province <name>      Province name or two-digit INE code
  --municipality <code>  Five-digit INE municipality code

Each record has one status: a demarcated road is not also listed as classified.
` + sharedFlagsHelp + `
Example: montes vias --municipality 47186 --type canada
`,
	"wetlands": `Usage: montes wetlands [filters]
Search the Spanish Wetland Inventory. Each record is a wetland or one of its subunits.

  --name <text>      Wetland or subunit name contains this text
  --region <name>    Autonomous community
` + sharedFlagsHelp + `
Example: montes wetlands --region Andalucía --name dulce
`,
	"designations": `Usage: montes designations [filters]
Search international designations.

  --type <type>      ` + strings.Join(iepnb.DesignationTypeValues(), " | ") + ` (default: all three)
  --name <text>      Site name contains this text
  --region <name>    Autonomous community

Red Natura 2000 and protected natural areas are out of scope: use natura2000-cli.
` + sharedFlagsHelp + `
Example: montes designations --type ramsar --region Extremadura
`,
	"inventory": `Usage: montes inventory [filters]
Search processed plots of the Fourth National Forest Inventory (IFN4).

  --province <name>      Province name or two-digit INE code
  --municipality <code>  Five-digit INE municipality code
  --species <code>       IFN tree species code, in any of the plot's three main species

Plot codes have the form province-estadillo-class-subclass, such as 28-0003-A-1.
IFN4 measurement units are inferred, because the upstream service does not state them.
` + sharedFlagsHelp + `
Example: montes inventory --province Madrid --species 21 --limit 5
`,
	"layers":  "Usage: montes layers [--human]\nList the supported WFS layers, observed record counts, and coverage. Works offline.\n",
	"mcp":     "Usage: montes mcp\nRun the read-only JSON-RPC 2.0 MCP server over stdin and stdout (one message per line).\n",
	"version": "Usage: montes version [--human]\nPrint the version (JSON by default).\n",
	"help":    "Usage: montes help [command]\nShow general usage or help for one command.\n",
}

func commandHelpText(cmd string) (string, bool) {
	text, ok := commandHelp[cmd]
	return text, ok
}
