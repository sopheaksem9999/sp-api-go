package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.laravel.com/console"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/handlers"
	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

// MaxLineBytes bounds one stdio message.
const MaxLineBytes = 1 << 20

// Command is `sp-api:mcp`: the MCP server over stdio, one JSON-RPC message per
// line in and one answer per line out. A line is a trusted local channel, so the
// caller is named on the command line (--principal, --tenant) and never taken
// from a message.
type Command struct {
	Server *Server
	// Input is the message stream; nil reads os.Stdin.
	Input io.Reader

	principal  string
	tenant     string
	schemaOnly bool
}

func (*Command) Name() string { return "sp-api:mcp" }

// Aliases is the PHP name of the command.
func (*Command) Aliases() []string { return []string{"sp-laravel-api:mcp"} }
func (*Command) Description() string {
	return "Serve the MCP protocol over stdio (one JSON-RPC message per line)"
}

// Flags declares the options.
func (c *Command) Flags(f *flag.FlagSet) {
	f.StringVar(&c.principal, "principal", "", "Id of the user the tools run as (required unless --schema-only)")
	f.StringVar(&c.tenant, "tenant", "", "Tenant the tools run in")
	f.BoolVar(&c.schemaOnly, "schema-only", false, "Serve the schema tools only (no caller needed)")
}

// ValidPrincipal says id is usable as a principal: 1 to 128 characters, no
// whitespace or control characters.
func ValidPrincipal(id string) bool {
	if id == "" || utf8.RuneCountInString(id) > 128 {
		return false
	}
	return !strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func (c *Command) Run(ctx context.Context, out *console.Console) error {
	s := c.Server
	refuse := func(format string, a ...any) error {
		fmt.Fprintf(out.Stderr(), format+"\n", a...)
		return console.Exit(1)
	}
	switch {
	case c.schemaOnly && !s.Settings.SchemaEnabled:
		return refuse("The MCP server is not enabled: set SP_API_MCP_ENABLED.")
	case !c.schemaOnly && !s.Settings.DataEnabled:
		return refuse("The MCP server is not enabled: set SP_RECORD_MCP_ENABLED.")
	}
	if !c.schemaOnly {
		if !ValidPrincipal(c.principal) {
			return refuse("--principal is required: the id of the user the tools run as (no whitespace or control characters, at most 128 characters).")
		}
		ctx = crud.WithActor(ctx, c.principal)
		if t := strings.TrimSpace(c.tenant); t != "" {
			ctx = handlers.WithTenant(ctx, t)
		}
	}
	in := c.Input
	if in == nil {
		in = os.Stdin
	}
	d := s.Dispatcher(c.schemaOnly)
	reader := bufio.NewReaderSize(in, 64<<10)
	enc := json.NewEncoder(out.Stdout())
	enc.SetEscapeHTML(false)
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		line, tooLong, err := readLine(reader, MaxLineBytes)
		if err != nil && len(line) == 0 && !tooLong {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return refuse("Reading the input failed.")
		}
		var answer any
		if tooLong {
			answer = protocol.ErrorResponse(nil, protocol.InvalidRequest, "Request too large")
		} else {
			line = []byte(strings.TrimSpace(string(line)))
			if len(line) == 0 {
				continue
			}
			answer = d.Serve(ctx, line).Body
		}
		if answer != nil {
			if err := enc.Encode(answer); err != nil {
				return refuse("Writing the output failed.")
			}
		}
		if err != nil {
			return nil
		}
	}
}

// readLine reads up to max bytes of one line; a longer one is skipped to its end
// and reported as tooLong, so one oversize message cannot take the process down.
func readLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		chunk, e := r.ReadSlice('\n')
		if !tooLong {
			line = append(line, chunk...)
			if len(line) > max+1 {
				line, tooLong = nil, true
			}
		}
		if errors.Is(e, bufio.ErrBufferFull) {
			continue
		}
		return line, tooLong, e
	}
}
