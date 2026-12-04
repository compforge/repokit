package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/compforge/repokit/apps/cli/internal/cli/command"
	"github.com/compforge/repokit/toolkit/go/depot"
	"github.com/compforge/repokit/toolkit/go/errs"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type diagnostic = command.Diagnostic

type artifact struct {
	Kind string `json:"kind"`
	Path string `json:"path"` // absolute path; explicitly requested export, caller-owned retention.
}

type commandResult struct {
	SchemaVersion string       `json:"schemaVersion"`
	Command       string       `json:"command"`
	Outcome       string       `json:"outcome"`
	Summary       string       `json:"summary"`
	Hint          string       `json:"hint,omitempty"`
	Diagnostics   []diagnostic `json:"diagnostics"`
	Data          any          `json:"data"`
	Artifacts     []artifact   `json:"artifacts"`
	Error         *errs.Error  `json:"error,omitempty"`
	Cost          commandCost  `json:"cost"`
}

// resultOutput retains typed data until the command's final outcome is known.
// +spec=JSON commands emit one final result, including errors and partial data, on stdout
// +why=Serializing in handlers loses results when a later export or maintenance step fails
// +link=../../../../docs/cli-output.md
type resultOutput struct {
	io.Writer
	result     commandResult
	structured bool
	recorded   bool
	writeErr   error
	started    time.Time
	exportPath string
}

func (o *resultOutput) Write(p []byte) (int, error) {
	n, err := o.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		o.writeErr = err
	}
	return n, err
}

func (o *resultOutput) RecordResult(data any) {
	o.recorded = true
	o.result.Data = data
	describeResult(&o.result, data)
}

// WriteJSON records data for serialization once the command outcome is known.
func (o *resultOutput) WriteJSON(data any) error {
	o.RecordResult(data)
	o.structured = true
	return nil
}

func addDiagnostic(w io.Writer, d diagnostic) {
	command.AddDiagnostic(w, d)
}

// resultFailure carries only the exit signal; the recorded report already owns
// the detailed diagnosis and must not acquire a second generic failure.
type resultFailure = command.ResultFailure

func (o *resultOutput) applyError(err error) {
	var reported *resultFailure
	if err == nil || errors.As(err, &reported) {
		return
	}
	var problem *errs.Error
	if !errors.As(err, &problem) {
		problem = usageFailure(err)
	}
	if report, ok := o.result.Data.(depot.Report); ok && (problem.Code == "depot.prepare_incomplete" || hasFailedRecipe(report)) {
		copy := *problem
		copy.Hint = depotRecoveryHint(report)
		problem = &copy
	}
	o.result.Error, o.result.Outcome = problem, "failed"
	if problem.Uncertain {
		o.result.Outcome = "unknown"
	}
	if !o.recorded {
		o.result.Summary = problem.Message
	} else {
		o.result.Summary += "; " + problem.Message
	}
}

func (o *resultOutput) finish(command string, err error, code int, stderr io.Writer) (int, error) {
	r := &o.result
	// Both destinations receive the same completed result. Delivery is outside measured command cost.
	r.Cost.WallSeconds = time.Since(o.started).Seconds()
	r.SchemaVersion, r.Command = "1.0", command
	if r.Outcome == "" {
		r.Outcome = "succeeded"
	}
	if r.Summary == "" {
		r.Summary = command + " completed"
	}
	if r.Diagnostics == nil {
		r.Diagnostics = []diagnostic{}
	}
	if r.Artifacts == nil {
		r.Artifacts = []artifact{}
	}
	o.applyError(err)
	var data []byte
	var exportedPath string
	if o.exportPath != "" {
		path, exportErr := filepath.Abs(o.exportPath)
		if exportErr == nil {
			r.Artifacts = append(r.Artifacts, artifact{Kind: "command_result", Path: path})
			data, exportErr = encodeResult(r)
			if exportErr == nil {
				exportErr = writeResultFile(path, data)
				if exportErr == nil {
					exportedPath = path
				}
			}
			if exportErr != nil {
				r.Artifacts = r.Artifacts[:len(r.Artifacts)-1]
			}
		}
		if exportErr != nil {
			problem := operationFailure("output.export_failed", "export", o.exportPath, exportErr)
			if r.Error == nil {
				o.applyError(problem)
			} else {
				// Keep the original terminal error, including unknown remote writes.
				r.Diagnostics = append(r.Diagnostics, diagnostic{Code: "output.export_failed", Severity: "error", Phase: "export", Subject: o.exportPath, Message: exportErr.Error()})
			}
			err = errors.Join(err, problem)
			if code == 0 {
				code = 1
			}
			data = nil
		}
	}
	if !o.structured {
		if err != nil {
			if r.Error != nil {
				fmt.Fprintln(stderr, "repocli:", r.Error.Text())
			} else {
				fmt.Fprintln(stderr, "repocli:", err)
			}
			for _, d := range r.Diagnostics {
				if d.Code == "output.export_failed" {
					fmt.Fprintln(stderr, "repocli:", d.Message)
				}
			}
		}
		if r.Hint != "" && (r.Error == nil || r.Error.Hint == "") {
			fmt.Fprintln(stderr, "Hint:", r.Hint)
		}
		if exportedPath == "" {
			return code, err
		}
		data = []byte(fmt.Sprintf("Result saved: %s\n", exportedPath))
	}
	// +spec=Output delivery failure does not imply the underlying action failed or may be safely retried
	var deliveryErr error
	if data == nil {
		data, deliveryErr = encodeResult(r)
	}
	if deliveryErr == nil {
		var n int
		n, deliveryErr = o.Writer.Write(data)
		if deliveryErr == nil && n != len(data) {
			deliveryErr = io.ErrShortWrite
		}
	}
	if deliveryErr != nil {
		o.writeErr = deliveryErr
		problem := &errs.Error{Code: "output.write_failed", Op: "output", Message: fmt.Sprintf("%v; command outcome=%s", deliveryErr, r.Outcome), Hint: "Reconcile side effects before retrying.", Cause: deliveryErr}
		fmt.Fprintln(stderr, "repocli:", problem.Text())
		if code == 0 {
			code = 1
		}
		err = errors.Join(err, problem)
	}
	return code, err
}

func encodeResult(result *commandResult) ([]byte, error) {
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// +spec=An explicit file export contains the same final result as JSON stdout, including diagnostics and cost
func writeResultFile(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".repocli-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Find JSON intent even if Cobra stops on an earlier invalid flag. Consume known
// flag values so a literal --json in a title/path is never interpreted as a flag.
func requestedJSON(root *cobra.Command, args []string) bool {
	flags := map[string]*pflag.Flag{}
	command, _, _ := root.Find(args)
	if command == nil {
		command = root
	}
	for cmd := command; cmd != nil; cmd = cmd.Parent() {
		collect := func(f *pflag.Flag) {
			flags["--"+f.Name] = f
			if f.Shorthand != "" {
				flags["-"+f.Shorthand] = f
			}
		}
		cmd.Flags().VisitAll(collect)
		cmd.PersistentFlags().VisitAll(collect)
	}
	enabled := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		name, value, assigned := strings.Cut(arg, "=")
		if name == "--json" {
			if !assigned {
				enabled = true
			} else if v, e := strconv.ParseBool(value); e == nil {
				enabled = v
			}
			continue
		}
		if f := flags[name]; f != nil && !assigned && f.NoOptDefVal == "" {
			i++
		}
	}
	return enabled
}

func (o *resultOutput) SetHint(hint string) { o.result.Hint = hint }

func (o *resultOutput) RecordDiagnostic(d command.Diagnostic) {
	o.result.Diagnostics = append(o.result.Diagnostics, d)
}
func (o *resultOutput) RecordPhase(p command.Phase) {
	o.result.Cost.Phases = append(o.result.Cost.Phases, p)
}
func (o *resultOutput) CurrentTiming() (float64, []command.Phase) {
	return time.Since(o.started).Seconds(), o.result.Cost.Phases
}
