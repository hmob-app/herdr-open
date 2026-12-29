# Test cases — send progress

Feature: `herdr-open send` transfer progress
Design: `docs/designs/send-progress.md`

| ID | Scenario | Expected |
|---|---|---|
| TC-PROG-001 | Send a file larger than the display threshold to a test server | Progress reaches the sent state, the reply succeeds, the line is cleared, and the existing stdout result is unchanged |
| TC-PROG-002 | Send with stderr redirected to a pipe or file | No progress bytes and no control sequences are written to stderr |
| TC-PROG-003 | Render 0%, a middle value, 100%, and an over-reported byte count | Percentages and bar widths are correct; values are clamped to 0–100 |
| TC-PROG-004 | Render an empty file | No progress bar is drawn and there is no divide-by-zero failure |
| TC-PROG-005 | Render names with ESC, control characters, invalid UTF-8, CJK text, and long names | Control/invalid characters become `?`; the line stays within the configured width |
| TC-PROG-006 | Render a line narrower than the bar plus suffix | The bar is omitted before the filename is truncated |
| TC-PROG-007 | Write small chunks with an injected clock | No render before 200 ms; at most one render per 100 ms; the waiting state appears once sending finishes |
| TC-PROG-008 | Complete a small transfer before the display threshold | No progress line flashes |
| TC-PROG-009 | Socket write returns `n > 0` together with an error | The `n` bytes are counted, the original write error is returned, and no progress error changes the result |
| TC-PROG-010 | Progress output writer fails | The file transfer still succeeds and the server receives every byte |
| TC-PROG-011 | Server refuses the file before reading the body | Progress is cleared before the existing refusal message; no partial file is left |
| TC-PROG-012 | Send several files in one invocation | Each file has independent counts and clears its own line; existing per-file results remain |
| TC-PROG-013 | Send quickly, then hold the server reply past the display delay | The bar is skipped; the waiting line appears and remains until the reply, then clears |
| TC-PROG-014 | Source shrinks or grows while it is being sent | A shrink fails and closes before the declared size is sent; a grow sends only the declared prefix and reports success without an extra-byte protocol error |
| TC-PROG-015 | The wait timer fires after the reply has already cleared the line | No late progress output appears |
| TC-PROG-016 | Redirect stderr to a pipe with an injected clock that would render | No progress bytes appear; stdout keeps its existing format |
| TC-PROG-017 | Send an empty file and hold the reply | The waiting line appears after the display delay even though no bar is drawn |
| TC-PROG-018 | Redraw or clear after the terminal shrinks | Only the current row is erased; earlier file results and other rows are preserved |

## Verification

- Unit tests use injected writers and clocks; no real terminal or `sleep` is required.
- The integration test reuses the in-process unix-socket test server.
- Run `go test -race ./...` and `GOOS=darwin GOARCH=arm64 go vet ./...`.