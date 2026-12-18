# Known failures

A known-failures file lists the Complement tests your homeserver does not pass yet. It lives in your homeserver's repo.

## Creating the file

Run the whole suite once and generate the file from the results:

```sh
cd ~/complement
COMPLEMENT_BASE_IMAGE=complement-myserver \
  go test -count=1 -timeout 10m -json ./tests/... > results.jsonl

go run ./cmd/known-failures update --full \
  --file ~/myserver/complement-known-failures.toml < results.jsonl
```

`go test` will exit non-zero here; that is expected. Every failing test is written to the file.

Then run the suite in fast mode, and give its output to `update --add-only`:

```sh
COMPLEMENT_BASE_IMAGE=complement-myserver \
COMPLEMENT_KNOWN_FAILURES=$HOME/myserver/complement-known-failures.toml \
COMPLEMENT_SKIP_KNOWN_FAILURES=1 \
  go test -count=1 -timeout 10m -json ./tests/... > fast.jsonl

go run ./cmd/known-failures update --add-only \
  --file ~/myserver/complement-known-failures.toml < fast.jsonl
```

Repeat this until `go test` passes, then commit the file to your repo.

This is needed because `update` records only the deepest tests that failed. Some parent tests fail for a reason of their own as well, for example an assertion after their subtests. In a default run their subtests fail too, so `update` records only the subtests. Fast mode skips those subtests and the parent fails alone. `update --add-only` adds the parent and keeps its subtests. Each level of nesting can take one more fast run. Usually one or two runs are enough.

The file is TOML. Each table is a Go package, and each line in it is one test.

```toml
["github.com/matrix-org/complement/tests/csapi"]
"TestRoomState/Parallel/GET_/publicRooms_lists_rooms" = {}
"TestRoomAlias/Parallel/m.room.canonical_alias_rejects_invalid_aliases#01" = { reason = "issue 123" }
"TestPartialStateJoin" = { skip = true, reason = "hangs the server" }
```

- The table name is the package's import path.
- The key is the test name exactly as `go test` prints it, in double quotes.
- `reason` is optional, except on skipped tests, where it is required.
- Naming a parent test covers all of its subtests.
- Add `skip = true` and a `reason` to any test that should be skipped

## Run the tests

You can run the tests in two modes, configurable via `COMPLEMENT_SKIP_KNOWN_FAILURES=1`:
 - If unset, `go test` will run known failing tests and so will return with a non-zero exit code.
 Pass the jsonl output of `go test -json` to:
 ```
 go run ./cmd/known-failures check --full \
  --file ~/myserver/complement-known-failures.toml < results.jsonl
 ```

 - If set, `go test` will _skip_ known failing tests, so you can just run the tests via `go test`.
   This is faster, which can be useful on PRs.


## Read the report

`check` exits non-zero if it reports any of these:

| Report | Meaning | What to do |
|---|---|---|
| Unexpected failure | A test that is not in the file failed. | Fix the regression. If it is a new upstream test, run `update`. |
| Unexpected pass | A test in the file passed. | Run `update`, or delete the line. |
| Stale entry (`--full` only) | A test in the file did not run. It was renamed or removed. | Run `update --full`, or delete the line. |
| Package error | A build error, panic or timeout outside any test. | Fix the run. |

## Everyday tasks

**You fixed a bug.** Delete the line in the same pull request as the fix.

**You updated Complement.** Do a default run (see [Run the tests](#run-the-tests)), then run `update --full` on the results, and finish with the fast runs from [Creating the file](#creating-the-file). Review the diff of your file: it shows exactly which tests changed.

**Run one test locally.** Skips from the file apply automatically:

```sh
COMPLEMENT_BASE_IMAGE=complement-myserver \
COMPLEMENT_KNOWN_FAILURES=$HOME/myserver/complement-known-failures.toml \
  go test -count=1 -timeout 10m -v -run TestRoomState ./tests/csapi
```

**Run a test that your file skips.** Leave `COMPLEMENT_KNOWN_FAILURES` unset:

```sh
COMPLEMENT_BASE_IMAGE=complement-myserver \
  go test -count=1 -timeout 10m -v -run TestPartialStateJoin ./tests/csapi
```

## Gotchas

- Always pass `-count=1`, as the commands above do. Complement reads its settings and your file before the tests start, where Go's test cache cannot see them, so without it `go test` can replay a cached result from a run with different settings or an older file.
- `-timeout 10m` is Go's default limit for each test package, written out in the commands above so you can change it. If your server is slow and a package hits the limit, the run ends with a package error and `update` refuses it: raise the limit.
- Only give `update` and `check --full` the output of a default run of the whole suite. When `COMPLEMENT_KNOWN_FAILURES` is set, both refuse the output of fast mode or of a run filtered with `-run` or `-skip`. The first run in [Creating the file](#creating-the-file) does not set it, so make sure that one is the whole suite.
- `update --add-only` accepts any run, because it never removes a line. It adds every failure, so do not give it the output of a pull request's run without reading what it adds: it would record a regression as a known failure.
- Plain `check` accepts a filtered run, but a parent test can then pass while a subtest that did not run still fails, so an entry for that parent is reported as an unexpected pass.
- Fast mode cannot tell you that a known failure now passes. Do a default run periodically.
- Skipped tests are never checked. If one is renamed upstream, its line matches nothing and the renamed test runs.
- If a parent test fails for a reason of its own, after one of its subtests failed as expected, `check` on a default run does not notice. Fast mode does, which is why [Creating the file](#creating-the-file) ends with fast runs.
- An entry for a parent test covers all of its subtests, including ones that pass: they no longer run in fast mode, and a regression in one of them is not reported.
