# bpmn-gates

**Which automated tasks can run before a person gets involved?** Give `gates` a BPMN diagram. For each automated task, it checks every route from a start event. If any route skips all human tasks, it prints a shortest bypass using the diagram's element IDs.

## When to use it

Use `gates` when reviewing a workflow change that could let automation act before a person sees the request. A reviewer following the usual route through a diagram can easily miss a shortcut through an exception branch.

Suppose your team requires a person to review every refund before the payment service issues it. Someone adds a fast path for small refunds. Run `gates` on the proposed BPMN file and look for the task that issues the refund.

- If the report shows `Request -> SmallRefund -> IssueRefund` as **ungated**, use those IDs to locate the shortcut and check whether its conditions allow a refund to skip review.
- If it shows **gated**, verify that the earlier human step is actually a refund review. A person entering the request also counts as a human step.
- If it shows **unreachable** or **no verdict**, check the connections or unsupported elements before drawing a conclusion.

Run it locally during design or in CI on each diagram change. If your process intentionally allows some automation before human review, use the JSON report to check the specific tasks that require review. The command's exit status covers all automated tasks.

## Try it

Build from the repository root with Go 1.23 or later. The command uses the Go standard library and reads local files.

```sh
go build -o gates ./cmd/gates
./gates examples/gated.bpmn
./gates examples/bypass.bpmn
```

The first diagram exits with status 0. The second intentionally exits with status 1 and prints this report.

```text
FILE                    TASK      KIND         STATUS   END PATH  SHORTEST BYPASS
"examples/bypass.bpmn"  Reshelve  serviceTask  ungated  yes       Return -> Route -> Reshelve
"examples/bypass.bpmn"  Notify    sendTask     gated    yes       -
```

In [the library example](examples/bypass.bpmn), the desk route includes a manual inspection. The routine route goes straight to `Reshelve`. Both routes then pass through a person at `Confirm` before `Notify` can run. To require inspection on both routes, change the `Routine` flow's target from `Reshelve` to `Inspect` and rerun the command.

## Run an audit

```sh
./gates [--json] FILE.bpmn [FILE.bpmn ...]
./gates --json examples/gated.bpmn examples/bypass.bpmn > report.json
./gates --help
./gates --version
```

Pass local, regular files. Directories, devices and named pipes return no verdict. Put flags before file paths. Use `--` before a path starting with a dash. On Windows, build with `go build -o gates.exe ./cmd/gates` and use `.\gates.exe`. For CI, run the compiled binary so the calling process gets the exact exit status.

| Exit | Meaning |
| --- | --- |
| 0 | Every file was analyzed and no reachable automated task had a bypass. |
| 1 | At least one task had a bypass and all files were analyzed. |
| 2 | A file had no verdict, or the command failed. This takes precedence over 1. |

The command continues after a file error. Long table reports repeat the header as batches are printed. Use JSON for automation and check the exit status before consuming the report. A file may have no automated tasks. An unreachable task gets its own row and does not trigger exit 1.

| Status | How to interpret it |
| --- | --- |
| `ungated` | At least one path reaches the task without a human task. Follow the IDs in the last column. |
| `gated` | The task is reachable and every path to it crosses a human task. Different paths can cross different human tasks. |
| `unreachable` | No start event leads to this task, even through human steps. Check the diagram's connections. |
| `no automated tasks` | The file was analyzed and contains no automated tasks of the supported types. JSON reports an empty task list. |
| `no verdict` | The file could not be read or lies outside the supported subset. The `SHORTEST BYPASS` column shows the error message. No partial graph is analyzed. |

**A human step does not prove approval.** The check detects the presence of a human task anywhere earlier on the path. It cannot tell who completed it, whether a reviewer had authority, or whether an approval covered a later action.

**All outgoing flows are treated as traversable.** The tool ignores conditions and default selection. A reported bypass may be impossible at runtime. Review its conditions before changing the process. A breadth-first search from all starts finds paths with the fewest sequence flows, breaking ties by start and outgoing flow order in the XML. Loops terminate in the search because each node is visited at most once per traversal.

`END PATH` reports whether at least one path leads from the task to an end event. A closed loop can show `no`. A loop with an exit can show `yes` even if some executions run forever. This column is independent of the exit status.

## JSON and source locations

`--json` writes one array to standard output, in argument order. Each file has a `file` path, an optional `process` ID, and a `tasks` array in XML order. For example, this is the first task from the bypass diagram.

```json
{
  "task": "Reshelve",
  "kind": "serviceTask",
  "status": "ungated",
  "start": 307,
  "end": 335,
  "can_reach_end": true,
  "path": ["Return", "Route", "Reshelve"]
}
```

Only ungated tasks include `path`. The zero-based byte range `[start, end)` covers the entire task element in the original file. Slice bytes before decoding text. No automated tasks gives `"tasks":[]`. A file with no verdict has `"tasks":null` and an `error` message. Treat reports as potentially sensitive because they include file paths and element IDs.

## Supported BPMN subset

Use one `process` in a `definitions` document with the [BPMN 2.0 model namespace](https://www.omg.org/spec/BPMN/2.0.2) `http://www.omg.org/spec/BPMN/20100524/MODEL`. Default and prefixed namespaces work.

| Role | Elements |
| --- | --- |
| Entry and exit | One or more `startEvent` elements, optional `endEvent` elements |
| Human | `manualTask`, `userTask` |
| Potential automated side effect | `serviceTask`, `scriptTask`, `sendTask`, `businessRuleTask` |
| Routing | `exclusiveGateway`, `sequenceFlow` with local `sourceRef` and `targetRef` |

The classification uses element types only. A script that just reads data is still reported. The tool never executes a process, runs a script, evaluates a decision table, or fetches resources named in XML.

Every node needs an ID. Process and flow IDs are optional unless referenced. IDs are unique across the document and match `[A-Za-z_][A-Za-z0-9_.-]{0,255}`. Flows cannot enter a start or leave an end. Supplied `incoming`, `outgoing`, and default flow references must match the graph. Text in documentation, scripts and conditions is ignored. Diagram layout is ignored under `BPMNDiagram`.

Unsupported process elements cause **no verdict** for that file. Examples include parallel and inclusive gateways, pools and lanes, subprocesses, call activities, boundary and intermediate events, and extension elements. Do not strip an unsupported branch to obtain a passing result.

The reader accepts UTF-8 XML, rejects DTDs, duplicate expanded attributes and undeclared prefixes, and limits each document to 8 MiB, 20,000 XML tokens, 20,000 attributes including namespace declarations, 1,000 elements and 48 levels of nesting. At most 128 namespace bindings may be in scope. Namespace URIs are limited to 2,048 bytes and incoming or outgoing reference text to 1,024 bytes before trimming. It checks a documented subset without performing schema validation.

## Use the Go reader

The same parser is available as `github.com/paralux-ai/bpmn-gates/reader`. For example, given an open `io.Reader` named `input`, use the following in a function that returns an error.

```go
process, err := reader.Read(input)
if err != nil {
    return err
}
for _, node := range process.Nodes {
    fmt.Printf("%s %s [%d,%d)\n", node.ID, node.Kind, node.Start, node.End)
}
return nil
```

`process.Flows` exposes each flow's ID, source, target and byte range. The reader returns an error without a graph when it cannot interpret a document.

## License

Copyright 2026 Paralux AI, Inc.

Licensed under the [Apache License, Version 2.0](LICENSE).
