// Copyright 2026 Paralux AI, Inc.
// SPDX-License-Identifier: Apache-2.0

// Command gates reports automated tasks reachable without a human step.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/paralux-ai/bpmn-gates/reader"
)

const version = "0.1.0"

type report struct {
	File    string    `json:"file"`
	Process string    `json:"process,omitempty"`
	Tasks   []finding `json:"tasks"`
	Error   string    `json:"error,omitempty"`
}

// Unix adds O_NONBLOCK so a FIFO cannot stall the open, even if the
// path is replaced between the initial check and opening the descriptor.
var inputFlags = os.O_RDONLY

func check(path string) report {
	r := report{File: path}
	before, err := os.Stat(path)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	if !before.Mode().IsRegular() {
		r.Error = "expected a regular file"
		return r
	}
	file, err := os.OpenFile(path, inputFlags, 0)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		r.Error = err.Error()
		return r
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		r.Error = "expected a regular file"
		return r
	}
	p, err := reader.Read(file)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	r.Process = p.ID
	r.Tasks = analyze(p)
	return r
}

func writeTable(out io.Writer, results []report) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "FILE\tTASK\tKIND\tSTATUS\tEND PATH\tSHORTEST BYPASS")
	for _, r := range results {
		name := strconv.QuoteToASCII(r.File)
		switch {
		case r.Error != "":
			fmt.Fprintf(w, "%s\t-\t-\tno verdict\t-\t%s\n", name, strconv.QuoteToASCII(r.Error))
		case len(r.Tasks) == 0:
			fmt.Fprintf(w, "%s\t-\t-\tno automated tasks\t-\t-\n", name)
		}
		for _, f := range r.Tasks {
			end := "yes"
			if !f.CanReachEnd {
				end = "no"
			}
			path := "-"
			if len(f.Path) > 0 {
				path = strings.Join(f.Path, " -> ")
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", name, f.Task, f.Kind, f.Status, end, path)
		}
	}
	return w.Flush()
}

func run(args []string, out, errOut io.Writer) int {
	flags := flag.NewFlagSet("gates", flag.ContinueOnError)
	flags.SetOutput(errOut)
	asJSON := flags.Bool("json", false, "write a JSON array instead of a table")
	showVersion := flags.Bool("version", false, "print the version and exit")
	flags.Usage = func() {
		fmt.Fprintln(errOut, "Usage: gates [--json] FILE.bpmn [FILE.bpmn ...]")
		fmt.Fprintln(errOut, "Find automated tasks reachable from a start without a user or manual task.")
		fmt.Fprintln(errOut, "Exit 0: no bypass found. 1: bypass found. 2: no verdict or command error.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *showVersion {
		if _, err := fmt.Fprintln(out, "gates", version); err != nil {
			fmt.Fprintln(errOut, "gates:", err)
			return 2
		}
		return 0
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return 2
	}
	code, err := audit(flags.Args(), *asJSON, out)
	if err != nil {
		fmt.Fprintln(errOut, "gates:", err)
		return 2
	}
	return code
}

// Keep memory proportional to one document plus a bounded table batch.
// Each bypass path can be long even when the XML itself is small.
func audit(paths []string, asJSON bool, out io.Writer) (int, error) {
	w := bufio.NewWriter(out)
	code := 0
	if asJSON {
		w.WriteByte('[')
	}
	var rows []report
	size := 0
	for i, path := range paths {
		r := check(path)
		if r.Error != "" {
			code = 2
		}
		for _, task := range r.Tasks {
			if task.Status == "ungated" && code == 0 {
				code = 1
			}
		}
		if asJSON {
			if i > 0 {
				w.WriteByte(',')
			}
			if err := json.NewEncoder(w).Encode(r); err != nil {
				return 2, err
			}
		} else {
			rows = append(rows, r)
			size += 1 + len(r.Tasks)
			for _, task := range r.Tasks {
				size += len(task.Path)
			}
			if size >= 4096 || i == len(paths)-1 {
				if err := writeTable(w, rows); err != nil {
					return 2, err
				}
				rows = nil
				size = 0
			}
		}
		if err := w.Flush(); err != nil {
			return 2, err
		}
	}
	if asJSON {
		w.WriteString("]\n")
	}
	return code, w.Flush()
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
