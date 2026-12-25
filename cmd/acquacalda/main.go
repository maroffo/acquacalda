// ABOUTME: Entry point of the acquacalda command: dispatches run, import-logger, import-calendar and replay
// ABOUTME: Usage and messages are in Italian; flag and argument errors exit 2, failures exit 1

// Command acquacalda decides when to heat an electric water heater on a Meross plug. Only an
// explicitly armed field trial can switch the relay.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/termometri"
)

const usage = `uso: acquacalda <comando> [opzioni]

comandi:
  run                       raccoglie i dati della presa, calcola le decisioni e serve l'API locale
  trial-start -confirm-15-days
                            autorizza una singola prova reale di 15 giorni
  import-logger <db>        importa i campioni del vecchio registratore (sola lettura sul file)
  import-calendar <file>    importa gli eventi di un file JSON {"events":[{"title","start","end"}]}
  replay [-from] [-to] [-json]
                            simula il serbatoio ombra su un periodo e stampa il rapporto

opzione comune:
  -config <file>            file di configurazione (predefinito ~/Library/Application Support/acquacalda/config.json)
`

// env is what the commands use from the process, so tests can replace it.
type env struct {
	stdout, stderr io.Writer
	loc            *time.Location // wall clock of the schedule and of dates on the command line
	now            func() time.Time
}

// usageError is a problem with the command line: exit status 2.
type usageError struct{ error }

func main() {
	os.Exit(cli(context.Background(), env{stdout: os.Stdout, stderr: os.Stderr, loc: time.Local, now: time.Now}, os.Args[1:]))
}

func cli(ctx context.Context, e env, args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(e.stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "trial-start":
		err = cmdTrial(ctx, e, args[1:])
	case "run":
		err = cmdRun(ctx, e, args[1:])
	case "import-logger":
		err = cmdImportLogger(ctx, e, args[1:])
	case "import-calendar":
		err = cmdImportCalendar(ctx, e, args[1:])
	case "replay":
		err = cmdReplay(ctx, e, args[1:])
	case "help", "-h", "-help", "--help":
		_, _ = fmt.Fprint(e.stdout, usage)
		return 0
	default:
		_, _ = fmt.Fprintf(e.stderr, "acquacalda: comando sconosciuto %q\n\n%s", args[0], usage)
		return 2
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, new(usageError)):
		_, _ = fmt.Fprintf(e.stderr, "acquacalda %s: %v\n", args[0], err)
		return 2
	default:
		_, _ = fmt.Fprintf(e.stderr, "acquacalda %s: %v\n", args[0], err)
		return 1
	}
}

// newFlags returns a flag set for a subcommand with the common -config flag.
func newFlags(name string, e env) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	def, err := config.DefaultPath()
	if err != nil {
		def = ""
	}
	return fs, fs.String("config", def, "file di configurazione")
}

// parse parses the flags; flag errors become usage errors, -h stays flag.ErrHelp.
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err}
	}
	return nil
}

// openTermometri opens the termometri database read-only. It is optional: on failure the
// service uses the configured fallback inlet temperature, and the reason goes to stderr.
func openTermometri(cfg config.Config, e env) *termometri.Reader {
	r, err := termometri.Open(cfg.Termometri.Database)
	if err != nil {
		_, _ = fmt.Fprintf(e.stderr, "avviso: termometri non disponibile, uso %g °C come temperatura dell'acqua in entrata: %v\n",
			cfg.Termometri.FallbackInletC, err)
		return nil
	}
	return r
}
