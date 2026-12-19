# ABOUTME: Technical debt found during acquacalda work and deliberately not addressed yet
# ABOUTME: One line per item, each pointing back to the plan or review round where it was found

- `internal/engine` usa i tipi di `internal/store` e `internal/termometri`, quindi l'API dipende dal driver SQLite: definire tipi propri del motore. Da: piano 2026-12-19_acquacalda, revisione 1 (m5).
- La decisione si ottiene solo passando dalla simulazione ombra: separare il rapporto dalla decisione prima della fase 3. Da: piano 2026-12-19_acquacalda, revisione 1 (m6).
- Le due righe ABOUTME in cima al README diventano titoli su GitHub: serve che il controllo automatico accetti commenti HTML nei file Markdown (modifica dell'ambiente di lavoro di Max). Da: revisione 1 (m7).
- Autenticazione dell'API (token o socket Unix) prima della fase 3. Da: piano, decisione 28.
