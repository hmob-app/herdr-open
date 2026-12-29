# Design Canvas — send progress

Feature: Show transfer progress while `herdr-open send` copies a file
Date: 2026-12-29
Status: Approved

## UI Mockup / Wireframe

The herdr popup and a normal terminal render one line on standard error:

```text
report.pdf [=========>          ]  47%  4.5 MiB / 9.6 MiB
```

After all bytes are written, the line says the file is waiting for the remote side:

```text
report.pdf: 9.6 MiB sent, waiting for remote…
```

The line updates in place. When the reply arrives, or the transfer fails, the line is
cleared; the existing success or error output remains the final output. Standard output
keeps its current format. The bar appears only after 200 ms; if the reply is still
pending then, the waiting line appears. A fast reply does not flash a line.

## Component Architecture

`sendFileWithProgress` performs the existing protocol exchange. A small `transferWriter`
wraps the socket writer, counts the `n` returned by each socket write, and hands it to
`transferProgress`; progress rendering errors never affect the transfer.

`transferProgress` owns byte counts, throttling, filename sanitization, line width and
in-place rendering. `runSend` enables it only when stderr is a real terminal and `TERM`
is not `dumb`. The copy loop renders without a rendering goroutine; a one-shot timer
shows the waiting state if a fast transfer's reply takes longer than the display delay.

## Data Flow Diagram

```text
file -> sendFileWithProgress -> transferWriter -> forwarded socket -> herdr-open serve
                                      |
                                      +-> transferProgress -> stderr (terminal only)
```

## Design Notes

- The sender knows the file size from `stat`, so the receiver protocol needs no change.
- Progress goes to stderr so scripts that consume stdout keep the same output.
- Non-terminal stderr produces no progress output and no control sequences.
- Updates are throttled to about 100 ms. The bar appears after 200 ms; a fast transfer
  shows only the waiting line if its reply is still pending after 200 ms.
- Percentages are clamped to 0–100. Empty files do not render a bar.
- The filename is sanitized for terminal display: invalid UTF-8 and control characters
  become `?`. Width is read from the terminal for every render (with `COLUMNS` and a
  conservative default as fallbacks); the bar is omitted before the filename is truncated.
- Redraws clear only the current row with ANSI erase-line, then draw the new line
  without padding. The cursor never moves to another row: after a resize a terminal
  may truncate or reflow old text, and moving up could erase an earlier result.
  Lines are drawn one column short of the terminal width so they do not wrap while
  active.
- Progress write failures are ignored and do not alter transfer results.
- Only the declared number of bytes is sent. A shrinking source fails before the server
  can save it; a growing source sends the declared prefix, so extra bytes never desync
  the protocol or cause a retry that leaves a second copy.
- Cancellation, refusal and a dropped connection clear the progress line before the
  existing error is printed.

## Review

A round-1 independent panel reviewed the design; 3 of 8 reviewers were available.
The design incorporates filename sanitization, width limiting, isolated progress
errors, no rendering goroutine, and the waiting state. Speed display was removed to
keep the line short and avoid misleading rates.