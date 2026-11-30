// Defines progress reporting interfaces and implementations.

package notion

import (
	"fmt"
	"io"
	"time"
)

// ExtractStats contains statistics about an extraction operation.
type ExtractStats struct {
	Pages     int
	Databases int
	Records   int
	Assets    int
	Errors    int
	Duration  time.Duration
}

// ProgressReporter is the interface for reporting extraction progress.
type ProgressReporter interface {
	OnStart(total int)
	OnProgress(current int, item string)
	OnWarning(msg string)
	OnError(err error)
	OnComplete(stats ExtractStats)
}

// CLIProgress writes progress to stdout/stderr.
type CLIProgress struct {
	Out io.Writer
	Err io.Writer
}

// OnStart is called when extraction begins.
func (p *CLIProgress) OnStart(total int) {
	_, _ = fmt.Fprintf(p.Out, "Found %d items to import\n\n", total)
}

// OnProgress is called for each item processed.
func (p *CLIProgress) OnProgress(current int, item string) {
	_, _ = fmt.Fprintf(p.Out, "[%d] %s\n", current, item)
}

// OnWarning is called for non-fatal issues.
func (p *CLIProgress) OnWarning(msg string) {
	_, _ = fmt.Fprintf(p.Err, "Warning: %s\n", msg)
}

// OnError is called for errors during extraction.
func (p *CLIProgress) OnError(err error) {
	_, _ = fmt.Fprintf(p.Err, "Error: %v\n", err)
}

// OnComplete is called when extraction finishes.
func (p *CLIProgress) OnComplete(stats ExtractStats) {
	_, _ = fmt.Fprintf(p.Out, "\nComplete!\n")
	_, _ = fmt.Fprintf(p.Out, "---------\n")
	_, _ = fmt.Fprintf(p.Out, "Databases: %d\n", stats.Databases)
	_, _ = fmt.Fprintf(p.Out, "Pages:     %d\n", stats.Pages)
	_, _ = fmt.Fprintf(p.Out, "Records:   %d\n", stats.Records)
	_, _ = fmt.Fprintf(p.Out, "Assets:    %d\n", stats.Assets)
	if stats.Errors > 0 {
		_, _ = fmt.Fprintf(p.Out, "Errors:    %d\n", stats.Errors)
	}
	_, _ = fmt.Fprintf(p.Out, "Duration:  %s\n", stats.Duration.Round(time.Second))
}

// NullProgress discards all progress updates.
type NullProgress struct{}

// OnStart is called when extraction begins.
func (p *NullProgress) OnStart(total int) {}

// OnProgress is called for each item processed.
func (p *NullProgress) OnProgress(current int, item string) {}

// OnWarning is called for non-fatal issues.
func (p *NullProgress) OnWarning(msg string) {}

// OnError is called for errors during extraction.
func (p *NullProgress) OnError(err error) {}

// OnComplete is called when extraction finishes.
func (p *NullProgress) OnComplete(stats ExtractStats) {}
