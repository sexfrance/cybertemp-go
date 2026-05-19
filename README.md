# cybertemp-go

[![Go Reference](https://pkg.go.dev/badge/github.com/sexfrance/cybertemp-go.svg)](https://pkg.go.dev/github.com/sexfrance/cybertemp-go)
[![Go Report Card](https://goreportcard.com/badge/github.com/sexfrance/cybertemp-go)](https://goreportcard.com/report/github.com/sexfrance/cybertemp-go)
[![MIT](https://img.shields.io/badge/license-MIT-blue.svg)](#license)

Go SDK for [CyberTemp](https://cybertemp.xyz) — disposable email inboxes for testing, automation, OTP flows, and AI agents.

- Spin up a temp inbox in one call
- Poll for incoming mail with `context.Context` timeouts
- Pull a one-time code out of the body without parsing HTML yourself
- Typed errors (`UpgradeRequiredError`, `RateLimitError`) for the responses you actually want to handle

Zero external runtime deps — just `net/http`, `encoding/json`, and the standard library.

## Install

```bash
go get github.com/sexfrance/cybertemp-go
```

You'll need an API key — get one at <https://www.cybertemp.xyz/settings>.

## Quickstart

```go
package main

import (
    "context"
    "fmt"
    "time"

    cybertemp "github.com/sexfrance/cybertemp-go"
)

func main() {
    ctx := context.Background()
    c := cybertemp.New("tk_...")

    inbox, err := c.CreateInbox(ctx, nil)
    if err != nil {
        panic(err)
    }
    fmt.Println("inbox:", inbox.Address)

    // Blocks until a message lands or 30s elapses
    otp, err := c.WaitForOTP(ctx, inbox.ID, 30*time.Second)
    if err != nil {
        panic(err)
    }
    fmt.Println("OTP:", otp)

    _ = c.DeleteInbox(ctx, inbox.ID)
}
```

## API

| Method | Notes |
|---|---|
| `CreateInbox(ctx, opts)` | `opts` may be nil. Pass `Username` / `Domain` to control the address. |
| `ListInboxes(ctx)` | Inboxes owned by this API key. |
| `ReadMessages(ctx, id, limit, offset)` | Most recent first. |
| `WaitForMessage(ctx, id, timeout, opts)` | Polls until a message arrives. `opts` may be nil. |
| `WaitForOTP(ctx, id, timeout)` | Pro plan and above. Extracts a 4–8 digit code from the body. |
| `DeleteInbox(ctx, id)` | Frees a slot against your plan limit. |

Full reference: <https://pkg.go.dev/github.com/sexfrance/cybertemp-go>.

## Errors

The two cases worth special-casing both come back as typed errors — use `errors.As`:

```go
var upgrade *cybertemp.UpgradeRequiredError
if errors.As(err, &upgrade) {
    // Free-tier user hit a Pro endpoint
    fmt.Println("upgrade required:", upgrade.RequiredTier)
    fmt.Println("visit:", upgrade.UpgradeURL)
    return
}

var rate *cybertemp.RateLimitError
if errors.As(err, &rate) {
    time.Sleep(rate.RetryAfter)
    // retry…
}
```

## Use cases

- **Playwright / chromedp tests** — sign up a fresh user every run, intercept the verification email, extract the OTP, click through. No mailbox mocking, no flaky shared inboxes.
- **AI agents** — spin up an inbox per agent task, let it sign up for services and confirm itself.
- **Manual QA** — Burst-create 50 inboxes for a workflow demo, then `DeleteInbox` them at the end.

## Links

- Website: <https://www.cybertemp.xyz>
- Get an API key: <https://www.cybertemp.xyz/settings>
- API docs: <https://www.cybertemp.xyz/api-docs>
- Go reference: <https://pkg.go.dev/github.com/sexfrance/cybertemp-go>

## License

MIT
