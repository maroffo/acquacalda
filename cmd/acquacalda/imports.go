// ABOUTME: The import-logger and import-calendar commands: samples from the old Python logger, events from a JSON file
// ABOUTME: Calendar events replace the stored ones over the span of the file, from the earliest start to the latest end

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/maroffo/acquacalda/internal/api"
	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/store"
)

// positional parses the flags and requires exactly one positional argument.
func positional(name, what string, e env, args []string) (cfg config.Config, arg string, err error) {
	fs, cfgPath := newFlags(name, e)
	if err := parse(fs, args); err != nil {
		return cfg, "", err
	}
	if fs.NArg() != 1 {
		return cfg, "", usageError{fmt.Errorf("uso: acquacalda %s [-config file] <%s>", name, what)}
	}
	cfg, err = config.Load(*cfgPath)
	return cfg, fs.Arg(0), err
}

func cmdImportLogger(ctx context.Context, e env, args []string) error {
	cfg, path, err := positional("import-logger", "database del registratore", e, args)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	n, err := st.ImportLogger(ctx, path)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(e.stdout, "importati %d campioni nuovi da %s\n", n, path)
	return err
}

func cmdImportCalendar(ctx context.Context, e env, args []string) error {
	cfg, path, err := positional("import-calendar", "file.json", e, args)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file struct {
		Events []api.CalendarEvent `json:"events"`
	}
	if err := api.DecodeJSON(bytes.NewReader(data), &file); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(file.Events) == 0 {
		return fmt.Errorf("%s: nessun evento, niente da importare", path)
	}
	// The span covers every instant named in the file, so that StoreEvents reports a reversed
	// event as such instead of as an empty period.
	u := api.CalendarUpdate{From: file.Events[0].Start, To: file.Events[0].Start, Events: file.Events}
	for _, ev := range file.Events {
		for _, t := range []time.Time{ev.Start, ev.End} {
			if t.Before(u.From) {
				u.From = t
			}
			if t.After(u.To) {
				u.To = t
			}
		}
	}
	events, err := u.StoreEvents()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if err := st.ReplaceEvents(ctx, u.From, u.To, events); err != nil {
		return err
	}
	_, err = fmt.Fprintf(e.stdout, "importati %d eventi; sostituiti quelli salvati dal %s al %s\n",
		len(events), when(u.From, e.loc), when(u.To, e.loc))
	return err
}
