package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// adminUsage is printed for `trelis admin` with bad arguments.
const adminUsage = `usage: trelis [-config file] admin <command>

  principal create [--operator] <name>
                                     create a Principal, print its ID; --operator
                                     lets it manage Group membership through the API
  principal set-operator <name> --on|--off
                                     make a Principal an operator, or not one
  group create <name>                create a Group, print its ID
  group add-member <group> <principal>
                                     add a Principal to a Group
  group remove-member <group> <principal>
                                     remove a Principal from a Group
  key create <principal>             issue an API key, print "<id>\t<key>"; the
                                     key is stored hashed and cannot be shown again
  key list <principal>               print "<id>\t<created>\t<active|revoked <time>>"
                                     for each key, oldest first; never the key
  key revoke <key-id>                stop that key from authenticating`

// errUsage marks a bad admin command line.
var errUsage = errors.New(adminUsage)

// adminCall is one parsed admin command line: the two-word command, its
// positional arguments and the flags that change how it runs.
type adminCall struct {
	command  string
	args     []string
	operator bool
}

// parseAdminCall splits args into the command, its arguments and the
// --operator flag principal create accepts, so runCommand and operatorErr
// read the same parse.
func parseAdminCall(args []string) (adminCall, error) {
	if len(args) < 2 {
		return adminCall{}, errUsage
	}
	call := adminCall{command: args[0] + " " + args[1], args: args[2:]}
	if call.command == "principal create" && len(call.args) > 0 && call.args[0] == "--operator" {
		call.operator = true
		call.args = call.args[1:]
	}
	return call, nil
}

// admin runs one operator command through s and writes its result to out.
func admin(ctx context.Context, s interfaces.PrincipalService, args []string, out io.Writer) error {
	call, err := parseAdminCall(args)
	if err != nil {
		return err
	}
	return operatorErr(runCommand(ctx, s, call, out), call)
}

// operatorError is a domain error worded as operators have always seen it,
// e.g. `auth: not found: principal "ghost"`, still matching the
// repository's sentinel with errors.Is.
type operatorError struct {
	msg string
	err error
}

func (e *operatorError) Error() string { return e.msg }
func (e *operatorError) Unwrap() error { return e.err }

// operatorErr rewords the repository's not-found and already-exists errors
// for the names on the parsed command line; other errors pass through.
func operatorErr(err error, call adminCall) error {
	if err == nil || len(call.args) == 0 {
		return err
	}
	name := call.args[0]
	if (call.command == "group add-member" || call.command == "group remove-member") &&
		errors.Is(err, repository.ErrPrincipalNotFound) && len(call.args) > 1 {
		name = call.args[1]
	}
	for _, m := range []struct {
		sentinel   error
		what, kind string
	}{
		{repository.ErrPrincipalNotFound, "not found", "principal"},
		{repository.ErrGroupNotFound, "not found", "group"},
		{repository.ErrAPIKeyNotFound, "not found", "key"},
		{repository.ErrPrincipalExists, "already exists", "principal"},
		{repository.ErrGroupExists, "already exists", "group"},
	} {
		if !errors.Is(err, m.sentinel) {
			continue
		}
		if m.kind == "key" {
			return &operatorError{fmt.Sprintf("auth: %s: key %s", m.what, name), err}
		}
		return &operatorError{fmt.Sprintf("auth: %s: %s %q", m.what, m.kind, name), err}
	}
	return err
}

func runCommand(ctx context.Context, s interfaces.PrincipalService, call adminCall, out io.Writer) error {
	cmd, rest := call.command, call.args
	need := func(n int) error {
		if len(rest) != n {
			return errUsage
		}
		return nil
	}

	switch cmd {
	case "principal create":
		if err := need(1); err != nil {
			return err
		}
		p, err := s.CreatePrincipal(ctx, rest[0], call.operator)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, p.ID)
		return err
	case "principal set-operator":
		if err := need(2); err != nil {
			return err
		}
		switch rest[1] {
		case "--on":
			return s.SetOperator(ctx, rest[0], true)
		case "--off":
			return s.SetOperator(ctx, rest[0], false)
		default:
			return errUsage
		}
	case "group create":
		if err := need(1); err != nil {
			return err
		}
		g, err := s.CreateGroup(ctx, rest[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, g.ID)
		return err
	case "group add-member":
		if err := need(2); err != nil {
			return err
		}
		return s.AddMember(ctx, rest[0], rest[1])
	case "group remove-member":
		if err := need(2); err != nil {
			return err
		}
		return s.RemoveMember(ctx, rest[0], rest[1])
	case "key create":
		if err := need(1); err != nil {
			return err
		}
		issued, key, err := s.CreateAPIKey(ctx, rest[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%s\t%s\n", issued.ID, key)
		return err
	case "key list":
		if err := need(1); err != nil {
			return err
		}
		keys, err := s.ListAPIKeys(ctx, rest[0])
		if err != nil {
			return err
		}
		for _, k := range keys {
			status := "active"
			if k.RevokedAt != nil {
				status = "revoked " + k.RevokedAt.UTC().Format(time.RFC3339)
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\n", k.ID, k.CreatedAt.UTC().Format(time.RFC3339), status); err != nil {
				return err
			}
		}
		return nil
	case "key revoke":
		if err := need(1); err != nil {
			return err
		}
		id, err := uuid.Parse(rest[0])
		if err != nil {
			return fmt.Errorf("key ID %q: %w", rest[0], err)
		}
		return s.RevokeAPIKey(ctx, id)
	default:
		return errUsage
	}
}
