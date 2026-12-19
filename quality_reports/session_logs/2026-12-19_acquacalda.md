# ABOUTME: Session log of 2026-12-19 for acquacalda phase 1 (vault unavailable, so kept in the repo)
# ABOUTME: Goal, what was built, review rounds, open questions for Max

## 2026-12-19: servizio acquacalda in dry run

- Obiettivo: servizio Go che decide quando scaldare lo scaldabagno su una presa Meross, con almeno due docce pronte fuori dalle fasce di risparmio; fase 1 solo dry run.
- Decisioni: righe 1-21 del piano prese con Max tramite domande; righe 22-33 a discrezione, registrate con il motivo.
- Costruito: I/O (configurazione, client firmato, SQLite, lettura di termometri), logica pura (serbatoio, fasce, politica, cicli, ombra), motore, API locale, comandi `run`, `replay`, `import-logger`, `import-calendar`, test end-to-end.
- Revisione: giro 1 (5 revisori) 1 critico, 18 importanti, 21 minori; giro 2 (test non coperti e riferimenti) 6 importanti, 14 minori. Tutto corretto tranne 3 minori rimandati in `quality_reports/plans/tech-debt.md`.
- Problemi trovati per strada: risparmio gonfiato dal confronto a stati finali diversi, poi dai buchi nei dati, poi dalla differenza fra dispersioni vere e modello; ora il paragone è lo scaldabagno sempre acceso simulato con lo stesso modello.
- Risultato sui dati veri: 47,6 ore, 0 docce fredde, risparmio 13,7% (circa 70 € l'anno), errore del modello -0,4%.
- Aperto: secondo parere Gemini (Docker non funzionava), pubblicazione su GitHub e installazione in dry run (decide Max), fase 2.
