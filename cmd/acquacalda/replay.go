// ABOUTME: The replay command: runs the dry run over a stored period and prints the report in Italian, or the Result as JSON
// ABOUTME: Dates on the command line are YYYY-MM-DD in local time (a -to date includes that day) or RFC 3339

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/maroffo/acquacalda/internal/config"
	"github.com/maroffo/acquacalda/internal/engine"
	"github.com/maroffo/acquacalda/internal/store"
)

func cmdReplay(ctx context.Context, e env, args []string) error {
	fs, cfgPath := newFlags("replay", e)
	fromFlag := fs.String("from", "", "inizio del periodo: AAAA-MM-GG (ora locale) o RFC 3339; predefinito il primo campione")
	toFlag := fs.String("to", "", "fine del periodo: AAAA-MM-GG include tutto quel giorno; un istante RFC 3339 è escluso; predefinito l'ultimo campione")
	asJSON := fs.Bool("json", false, "stampa il risultato in JSON")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageError{fmt.Errorf("argomenti inattesi: %v", fs.Args())}
	}
	var from, to time.Time
	var err error
	if *fromFlag != "" {
		if from, err = parseWhen(*fromFlag, e.loc, false); err != nil {
			return usageError{fmt.Errorf("-from: %w", err)}
		}
	}
	if *toFlag != "" {
		if to, err = parseWhen(*toFlag, e.loc, true); err != nil {
			return usageError{fmt.Errorf("-to: %w", err)}
		}
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if to.IsZero() {
		latest, ok, err := st.LatestSample(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("nessun campione nel database: importa prima i dati con acquacalda import-logger <percorso>")
		}
		to = latest.At.Add(time.Second)
	}
	defaultFrom := from.IsZero()
	if defaultFrom {
		from = time.Unix(0, 0) // the first sample, set below from the result
	}
	if !from.Before(to) {
		return errors.New("-from deve venire prima di -to")
	}

	d := engine.Deps{Config: cfg, Store: st, Location: e.loc}
	if r := openTermometri(cfg, e); r != nil {
		defer func() { _ = r.Close() }()
		d.Outdoor = r
	}
	// A zero now: the decision is taken where the simulation ends, whatever the wall clock.
	res, err := engine.Evaluate(ctx, d, from, to, time.Time{}, nil)
	if err != nil {
		return err
	}
	if defaultFrom && !res.DataStart.IsZero() {
		res.From = res.DataStart // no sample lies before it: the evaluation is the same
	}
	if *asJSON {
		enc := json.NewEncoder(e.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	return writeReport(e.stdout, res, e.loc)
}

// parseWhen reads YYYY-MM-DD as local midnight (the next midnight when endOfDay, so that a
// -to date includes its day) or an RFC 3339 instant.
func parseWhen(s string, loc *time.Location, endOfDay bool) (time.Time, error) {
	if t, err := time.ParseInLocation(time.DateOnly, s, loc); err == nil {
		if endOfDay {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("data %q non valida: usa AAAA-MM-GG o RFC 3339 (2026-12-17T08:00:00+01:00)", s)
	}
	return t, nil
}

// writeReport prints the result in Italian.
func writeReport(w io.Writer, res engine.Result, loc *time.Location) error {
	p := &printer{w: w}
	p.f("Periodo richiesto: dal %s al %s\n", when(res.From, loc), when(res.To, loc))
	if res.Samples == 0 {
		p.f("Dati: nessun campione\n")
	} else {
		p.f("Dati: %d campioni, dal %s al %s\n", res.Samples, when(res.DataStart, loc), when(res.DataEnd, loc))
	}
	cutoff := 0
	for _, c := range res.Cycles {
		if c.EndedByCutoff {
			cutoff++
		}
	}
	p.f("Cicli: %d (%d terminati con lo stacco del termostato)\n", len(res.Cycles), cutoff)
	for _, warning := range res.Warnings {
		p.f("Avviso: %s\n", warning)
	}
	if !res.EnoughData {
		p.f("%s\n", res.Message)
		if ns := res.NotSimulated; !ns.Start.IsZero() {
			p.f("Non simulato: dal %s al %s\n", when(ns.Start, loc), when(ns.End, loc))
		}
		return p.err
	}

	p.f("Periodo simulato: dal %s al %s (%s ore)\n", when(res.Start, loc), when(res.End, loc), num(res.End.Sub(res.Start).Hours(), 1))
	if ns := res.NotSimulated; ns.Start.Before(ns.End) {
		p.f("Non simulato (prima del primo stacco del termostato): dal %s al %s\n", when(ns.Start, loc), when(ns.End, loc))
	}
	var drawn float64
	for _, d := range res.Draws {
		drawn += d.KWh
	}
	fromGaps := 0
	for _, d := range res.Draws {
		if d.FromGap {
			fromGaps++
		}
	}
	if fromGaps > 0 {
		p.f("Prelievi stimati: %d, in totale %s kWh (%d da lacune: il totale della lacuna, messo al suo inizio)\n",
			len(res.Draws), num(drawn, 2), fromGaps)
	} else {
		p.f("Prelievi stimati: %d, in totale %s kWh\n", len(res.Draws), num(drawn, 2))
	}
	p.f("Energia vera (misurata dalla presa, per verificare il modello): %s kWh, %s €\n", num(res.Real.KWh, 2), num(res.Real.EUR, 2))
	approx := ""
	if res.Approximate {
		approx = " (approssimato)"
		p.f("Confronto approssimato: nelle lacune i prelievi sono stimati in blocco, o sconosciuti alla fine dei dati\n")
	}
	if res.EndStateApproximate {
		p.f("Serbatoio vero alla fine: %s °C, approssimato: i prelievi dopo l'ultimo stacco del termostato non sono noti\n", num(res.RealEndC, 1))
	} else {
		p.f("Serbatoio vero alla fine: %s °C, stimato dall'ultimo stacco del termostato\n", num(res.RealEndC, 1))
	}
	b := res.Baseline
	p.f("Sempre acceso simulato (stesso modello, stessi prelievi): %s kWh, %s €, serbatoio alla fine %s °C\n",
		num(b.KWh, 2), num(b.EUR, 2), num(b.FinalC, 1))
	p.f("%s\n", bandLine(res.ThermostatBand))
	modelError := ""
	if b.ModelErrorPercent != nil {
		modelError = " (" + signed(*b.ModelErrorPercent, 1) + "%)"
	}
	p.f("Errore del modello (energia vera meno sempre acceso simulato, a parità di serbatoio finale): %s kWh%s%s\n",
		signed(b.ModelErrorKWh, 2), modelError, approx)
	p.f("\nLegenda: frazione utile = quota del calore del serbatoio che le docce riescono a usare; " +
		"ombra = serbatoio simulato comandato dal servizio; sempre acceso = lo stesso serbatoio simulato " +
		"con lo scaldabagno sempre acceso, il termine di confronto dei risparmi; " +
		"vero = scaldabagno reale, sempre acceso durante il dry run\n")

	for _, sh := range res.Shadows {
		label := ""
		if sh.Primary {
			label = " (configurata)"
		}
		p.f("\nFrazione utile %s%s:\n", num(sh.UsableFraction, 2), label)
		p.f("  energia ombra %s kWh, %s €\n", num(sh.KWh, 2), num(sh.EUR, 2))
		p.f("  serbatoio alla fine: ombra %s °C, sempre acceso %s °C\n", num(sh.FinalC, 1), num(b.FinalC, 1))
		p.f("  energia ombra a parità di serbatoio finale %s kWh, %s €\n", num(sh.AdjustedKWh, 2), num(sh.AdjustedEUR, 2))
		p.f("  risparmio rispetto allo scaldabagno sempre acceso, simulato con lo stesso modello: %s kWh, %s €%s%s\n",
			num(sh.SavedKWh, 2), num(sh.SavedEUR, 2), percent(sh.SavedKWh, b.KWh), approx)
		p.f("  docce fredde: %d\n", len(sh.ColdShowers))
		for _, c := range sh.ColdShowers {
			p.f("    %s: prelievo %s kWh, disponibili %s kWh\n", shortWhen(c.At, loc), num(c.DrawKWh, 2), num(c.AvailableKWh, 2))
		}
		p.f("  minuti con meno docce del richiesto: %d\n", sh.DeficitMinutes)
	}

	if len(res.Gaps) == 0 {
		p.f("\nLacune nei dati (prelievi stimati in blocco o sconosciuti): nessuna\n")
	} else {
		p.f("\nLacune nei dati (prelievi stimati in blocco o sconosciuti): %d\n", len(res.Gaps))
		for _, g := range res.Gaps {
			p.f("  dal %s al %s (%s ore)\n", when(g.Start, loc), when(g.End, loc), num(g.End.Sub(g.Start).Hours(), 1))
		}
	}
	return p.err
}

// printer keeps the first write error, so the report reads as a list of lines.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) f(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, args...)
	}
}

var weekdays = [...]string{"dom", "lun", "mar", "mer", "gio", "ven", "sab"}

// when formats t as "lun 07/01/2030 17:03" in loc.
func when(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	return weekdays[t.Weekday()] + " " + t.Format("02/01/2006 15:04")
}

// shortWhen formats t as "lun 07/01 17:03" in loc.
func shortWhen(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	return weekdays[t.Weekday()] + " " + t.Format("02/01 15:04")
}

// num formats x with the given decimals and the decimal comma.
func num(x float64, decimals int) string {
	return strings.Replace(strconv.FormatFloat(x, 'f', decimals, 64), ".", ",", 1)
}

// bandLine reports the thermostat band the baseline uses and the one measured in the data.
func bandLine(b engine.ThermostatBand) string {
	line := "Banda del termostato: configurata " + num(b.ConfiguredK, 1) + " K, "
	if b.EstimatedK == nil {
		return line + "nessun ciclo di sole dispersioni per stimarla"
	}
	cycles := strconv.Itoa(b.Cycles) + " cicli"
	if b.Cycles == 1 {
		cycles = "1 ciclo"
	}
	return line + "stimata dai cicli di sole dispersioni " + num(*b.EstimatedK, 1) + " K (" + cycles + ")"
}

// signed is num with an explicit sign; a value that rounds to zero carries none.
func signed(x float64, decimals int) string {
	s := strings.TrimPrefix(num(x, decimals), "-")
	switch {
	case strings.Trim(s, "0,") == "":
		return s
	case x > 0:
		return "+" + s
	}
	return "-" + s
}

// percent is " (12,3%)" of part over whole, or empty when whole is not positive.
func percent(part, whole float64) string {
	if whole <= 0 {
		return ""
	}
	return " (" + num(100*part/whole, 1) + "%)"
}
