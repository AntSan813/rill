These Temporal histories were captured from the workflow definitions at `aa491a0`, before the durable-wait change, using the Go SDK's isolated `testsuite.StartDevServer` and fixture Activities. No application data or provider transport was used.

The fixtures cover a ready station, station/dialogue child execution, a durable deferral timer, exhausted infrastructure retries, an overlong corrected draft and rejection after the final editorial review. `TestProductionWorkflowsReplayLegacyHistories` replays them through the registered production workflows with `worker.NewWorkflowReplayer`. The companion negative control schedules an incompatible first Activity and must be rejected.

Keep these historical command sequences unchanged when updating workflow implementations. Regenerating them from the new code would hide replay incompatibilities.
