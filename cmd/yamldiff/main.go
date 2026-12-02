// Command yamldiff is the command-line entry point for the semantic YAML
// diff and comment-preserving merge tool.
//
//	Diff:  yamldiff [diff] [--key pattern=field] [--json] <old.yaml> <new.yaml>
//	Apply: yamldiff apply [--key pattern=field] <old.yaml> <new.yaml> [out.yaml]
//
// Diff prints one change per line. Exit codes: 0 = no differences,
// 1 = differences found, 2 = usage or input error.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"semantic-yaml-diff/yamldiff"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usageText = `yamldiff — semantic YAML subset diff with comment-preserving merge

Usage:
  yamldiff [diff] [options] <old.yaml> <new.yaml>
      Print one semantic change per line.
      Exit codes: 0 = no changes, 1 = changes, 2 = input/usage error.

  yamldiff apply [options] <old.yaml> <new.yaml> [out.yaml]
      Produce the merged document: new structure/order/scalar spelling plus
      old comments transported by node identity. With out.yaml the result is
      written atomically; a parse failure creates nothing and leaves an
      existing out.yaml untouched. Without out.yaml the merged YAML is
      printed to stdout.

Options:
  --key <pattern>=<field>  Match lists at <pattern> by <field> instead of the
                           default key "name". Patterns are dotted paths with
                           indices ignored (e.g. spec.ports); '*' matches one
                           segment. Repeatable; first matching rule wins.
                           Example: --key spec.ports=containerPort
  --json                   Emit the change list as a JSON array (diff only).
  -h, --help               Show this help.

Change lines look like:
  变更 [change] spec.ports[name=metrics].containerPort: 9090 -> 9091
  新增 [add] spec.ports[name=admin]
  移动 [move] spec.containers[name=sidecar]: index 1 -> 0

Values under keys matching password/secret/token/apikey/privatekey
(case-insensitive, ignoring '-' and '_') are always printed as <redacted>.
Fallback from keyed to index comparison is reported as a warning on stderr
and does not change the exit code.
`

// run executes the CLI with explicit streams so it can be tested in-process.
func run(args []string, stdout, stderr io.Writer) int {
	command := "diff"
	var positional []string
	var rules []yamldiff.KeyRule
	asJSON := false

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help":
			fmt.Fprint(stdout, usageText)
			return 0
		case a == "diff" && len(positional) == 0:
			command = "diff"
		case a == "apply" && len(positional) == 0:
			command = "apply"
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "--key="):
			rule, err := parseKeyRule(strings.TrimPrefix(a, "--key="))
			if err != nil {
				fmt.Fprintf(stderr, "yamldiff: %v\n", err)
				return 2
			}
			rules = append(rules, rule)
		case a == "--key":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "yamldiff: --key requires a pattern=field argument")
				return 2
			}
			i++
			rule, err := parseKeyRule(args[i])
			if err != nil {
				fmt.Fprintf(stderr, "yamldiff: %v\n", err)
				return 2
			}
			rules = append(rules, rule)
		case strings.HasPrefix(a, "--"):
			fmt.Fprintf(stderr, "yamldiff: unknown option %q\n", a)
			fmt.Fprint(stderr, "Run 'yamldiff --help' for usage.\n")
			return 2
		default:
			positional = append(positional, a)
		}
	}

	opts := make([]yamldiff.Option, 0, len(rules))
	if len(rules) > 0 {
		opts = append(opts, yamldiff.WithKeyRules(rules...))
	}

	switch command {
	case "diff":
		return runDiff(positional, opts, asJSON, stdout, stderr)
	case "apply":
		return runApply(positional, opts, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "yamldiff: unknown command %q\n", command)
		return 2
	}
}

func parseKeyRule(s string) (yamldiff.KeyRule, error) {
	sep := strings.IndexByte(s, '=')
	if sep < 0 {
		sep = strings.IndexByte(s, ':')
	}
	if sep <= 0 || sep == len(s)-1 {
		return yamldiff.KeyRule{}, fmt.Errorf("invalid --key value %q: expected pattern=field", s)
	}
	pattern := strings.TrimSpace(s[:sep])
	key := strings.TrimSpace(s[sep+1:])
	if pattern == "" || key == "" {
		return yamldiff.KeyRule{}, fmt.Errorf("invalid --key value %q: pattern and field must be non-empty", s)
	}
	return yamldiff.KeyRule{Pattern: pattern, Key: key}, nil
}

func runDiff(positional []string, opts []yamldiff.Option, asJSON bool, stdout, stderr io.Writer) int {
	if len(positional) != 2 {
		fmt.Fprintln(stderr, "usage: yamldiff [diff] [--key pattern=field] [--json] <old.yaml> <new.yaml>")
		return 2
	}
	oldDoc, err := yamldiff.ReadFile(positional[0])
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: cannot read old file: %v\n", err)
		return 2
	}
	newDoc, err := yamldiff.ReadFile(positional[1])
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: cannot read new file: %v\n", err)
		return 2
	}

	changes, warnings, err := yamldiff.DiffDetailed(oldDoc, newDoc, opts...)
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: %v\n", err)
		return 2
	}

	for _, w := range warnings {
		fmt.Fprintln(stderr, yamldiff.FormatWarning(w))
	}

	if asJSON {
		data, err := yamldiff.MarshalChangesJSON(changes)
		if err != nil {
			fmt.Fprintf(stderr, "yamldiff: %v\n", err)
			return 2
		}
		stdout.Write(data)
		fmt.Fprintln(stdout)
	} else {
		for _, c := range changes {
			fmt.Fprintln(stdout, yamldiff.FormatChange(c))
		}
	}

	if len(changes) > 0 {
		return 1
	}
	return 0
}

func runApply(positional []string, opts []yamldiff.Option, stdout, stderr io.Writer) int {
	if len(positional) < 2 || len(positional) > 3 {
		fmt.Fprintln(stderr, "usage: yamldiff apply [--key pattern=field] <old.yaml> <new.yaml> [out.yaml]")
		return 2
	}
	oldPath, newPath := positional[0], positional[1]

	if len(positional) == 3 {
		outPath := positional[2]
		if err := yamldiff.ApplyFile(oldPath, newPath, outPath, opts...); err != nil {
			fmt.Fprintf(stderr, "yamldiff: apply failed: %v\n", err)
			return 2
		}
		return 0
	}

	oldDoc, err := yamldiff.ReadFile(oldPath)
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: cannot read old file: %v\n", err)
		return 2
	}
	newDoc, err := yamldiff.ReadFile(newPath)
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: cannot read new file: %v\n", err)
		return 2
	}
	merged, err := yamldiff.Apply(oldDoc, newDoc, opts...)
	if err != nil {
		fmt.Fprintf(stderr, "yamldiff: apply failed: %v\n", err)
		return 2
	}
	fmt.Fprint(stdout, merged)
	return 0
}
