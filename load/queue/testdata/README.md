# Queue evidence sample

These files reproduce one comparison without a remote or a running watcher.
From the repository root, run

```sh
go run ./load/queue -evidence -keep-tip -trace load/queue/testdata/changes.json -timings load/queue/testdata/timings.json
```

`changes.json` is a JSON array of edits. Times are seconds relative to the
first edit being ready. Earlier bases can have negative times. The simulator
starts with a verified main and no work in flight.

| Field | Meaning |
| --- | --- |
| `ready` | When the agent can start checking |
| `base` | Time of the main snapshot the branch started from |
| `area` | `engine`, `page`, `both` or `other`. Every edit affects the common checks. |
| `part` | 1 to 4 for one hypothetical engine part, zero or absent for shared inputs |
| `evidence` | Whether the agent checks its edit before handing it over |

The sample approximates the last 100 landing runs through `f28466a5`. Of
164 submissions, three had no changes outside ignored files. The other 161
use the changes from each first parent to its landing, grouped by engine and
page inputs. For the narrowing experiment only, the five edits confined to
`internal/engine/sim_*_test.go` are assigned to part 4. Whether these files
can safely be isolated needs separate verification.

Handover time is the landing timestamp less its recorded wait. The base is
the timestamp of the most recent first-parent commit on main reachable from
the submitted tip. Evidence is approximated by a matching engine test pass
in the tip's history for engine edits, or a matching package test pass for
other edits. For those tips, subtract the longest affected agent duration
from handover to estimate readiness. Clamp the base to readiness when
needed. The simulator recomputes handovers and batches for each policy.

`timings.json` contains the fast check medians from `trib bottlenecks -n 100
-json` for 2026-12-25 22:08 to 2026-12-26 01:21 UTC. This timing sample
includes unsuccessful attempts in its window. Its durations are medians of
successful checks. The workload includes only changes that landed.

The edits approximate arrival times and overlap. They omit file contents,
branch names, agent identities and stack dependencies. Replaying them
cannot reproduce exact historical evidence keys or wall-clock waits.
