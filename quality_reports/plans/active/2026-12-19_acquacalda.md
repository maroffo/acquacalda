# ABOUTME: Living ExecPlan for acquacalda: a Go service that decides when to heat an electric water heater on a Meross plug
# ABOUTME: Phase 1 is the dry-run service (collector, tank model, policy, shadow simulation, API); later phases add the SwiftUI app and live control

# acquacalda: piano di lavoro

Stato: **attivo**. Documento vivo: va aggiornato durante il lavoro. Fatti misurati in
`quality_reports/research/2026-12-19_misure-scaldabagno.md`.

## Obiettivo

Un servizio che accende e spegne la presa dello scaldabagno in modo da avere **sempre almeno due docce
pronte**, tranne nelle fasce in cui nessuno si lava, scaldando il meno possibile. Il servizio usa solo
la presa (potenza, acceso/spento), il meteo e il calendario: niente sonde sul serbatoio.

Prima di comandare la presa, il servizio lavora in **dry run**: calcola le decisioni, simula un
serbatoio "ombra" comandato da quelle decisioni e le confronta con i prelievi veri, senza toccare la presa.

## Fasi

1. **Servizio in dry run (questa sessione).** Raccolta dati dalla presa, modello del serbatoio, regole,
   simulazione ombra, rapporto sul periodo misurato, API HTTP locale, importazione dei dati del registratore.
2. **App SwiftUI per macOS.** Barra dei menu e finestra con grafici; legge il calendario con EventKit e lo
   passa al servizio. Piano a parte, dopo la fase 1.
3. **Comando reale della presa.** Solo dopo che Max ha valutato i risultati del dry run e dato il via.

## Decisioni

Tabella in sola aggiunta: per cambiare una decisione si aggiunge una riga che la sostituisce.

| # | Decisione | Scelta | Motivo | Da rivedere se |
|---|---|---|---|---|
| 1 | Progetto separato da termometri | Repo nuovo `acquacalda` | Termometri misura, questo comanda: deve girare sempre e fallire in sicurezza | - |
| 2 | Obiettivo | Sempre almeno 2 docce pronte, tranne nelle fasce di risparmio | Scelta di Max | Le docce fredde nel dry run sono frequenti |
| 3 | Ingressi | Solo presa, meteo, calendario | Scelta di Max | Il dry run mostra stime troppo sbagliate |
| 4 | Manopola | Resta al massimo (circa 90 °C); il servizio decide quanto scaldare | Scelta di Max | - |
| 5 | Protezione | 4 timer della presa la accendono ogni giorno (orari in configurazione); il servizio la spegne se non serve | Se il servizio si ferma lo scaldabagno resta acceso | - |
| 6 | Dove gira e linguaggio | Mac, Go; la destinazione finale si decide dopo, accettando una riscrittura | Scelta di Max | - |
| 7 | Fasce di risparmio | Una fascia notturna tutti i giorni e una fascia diurna nei giorni feriali; orari e giorni in configurazione, mai nel repo (dicono quando la casa è vuota) | Scelta di Max | - |
| 8 | Giorni a casa | Interruttore "A casa" nell'app che disattiva la fascia diurna | Scelta di Max; "Vacanza" nel calendario ha un altro significato | - |
| 9 | Accensione a mano | Dal telefono o con "scalda adesso": resta accesa 2 ore, poi si torna al programma | Scelta di Max | - |
| 10 | Carica piena | Una volta a settimana fino allo stacco del termostato | Legionella e ricalibrazione della stima | - |
| 11 | Calendario | Allenamenti: la fascia diurna si allunga fino alla fine del primo allenamento della giornata. Evento "Vacanza": tutti via, il serbatoio può raffreddarsi, va riscaldato prima della fine. Evento "<Nome> a <luogo>": quella persona è via, basta una doccia pronta invece di due | Scelte di Max | - |
| 12 | Chi legge il calendario | L'app sul Mac (EventKit) e lo passa al servizio; se l'app è chiusa il servizio usa gli ultimi eventi ricevuti, poi il programma normale | Go non usa EventKit | Il servizio lascia il Mac (servirà CalDAV) |
| 13 | Meteo e temperatura dell'acqua in entrata | Database di termometri in sola lettura (sensore esterno, meteo di Apple) | Dati già raccolti, nessuna chiave nuova | Il servizio lascia il Mac |
| 14 | App sul Mac | Grafici delle accensioni con calendario e meteo, "A casa", docce disponibili, "scalda adesso", avvisi, costi | Scelta di Max | - |
| 15 | Repository | Pubblico, come termometri: nomi, parole chiave del calendario, orari, indirizzo della presa e posizione stanno in un file di configurazione fuori dal repo | Scelta di Max; privacy | - |
| 16 | Dry run | Il servizio calcola e salva le decisioni senza comandare la presa; un serbatoio "ombra" simulato mostra cosa sarebbe successo | Richiesta di Max: capire se le decisioni hanno senso | - |
| 17 | SQLite in Go | `modernc.org/sqlite`, senza cgo | Un solo eseguibile, compilazione incrociata facile | - |
| 18 | Carica piena settimanale (discrezione) | Giorno e ora in configurazione; predefinito un pomeriggio del fine settimana | Nessuna fascia di risparmio in quel momento | Max preferisce un altro momento |
| 19 | Parametri iniziali del modello (discrezione) | Doccia 65 L a 38 °C; frazione utile del serbatoio 0,85; dispersioni 60 W a 90 °C con ambiente a 18 °C; isteresi 3 K; margine 10 minuti sul preriscaldamento | Dalle misure della settimana | Il dry run mostra docce fredde o sprechi |
| 20 | API | HTTP JSON solo su 127.0.0.1, porta configurabile (8765) | Serve all'app sul Mac, non deve uscire dalla macchina | - |
| 21 | Lingua | README e interfaccia in italiano, codice e commit in inglese, come termometri | Coerenza con l'altro progetto | - |
| 22 | Rumore delle dispersioni (discrezione) | Un prelievo stimato sotto 0,1 kWh vale zero | Le dispersioni vere di giorno (circa 73 W) superano il modello (60 W): ogni ciclo di sole dispersioni produrrebbe un falso prelievo di circa 0,03 kWh | Il rapporto perde prelievi veri piccoli |
| 23 | Sensibilità (discrezione) | `replay` calcola il rapporto anche con frazione utile 0,7 e 1,0 | La frazione utile non è misurabile con la sola presa: il rapporto deve mostrare quanto pesa | - |
| 24 | Cicli senza stacco (discrezione) | Un ciclo che non finisce con lo stacco (presa spenta a mano, buco nei dati) non produce prelievi: il periodo è segnato come lacuna nel rapporto | Senza stacco non si sa quanto è stato prelevato | - |
| 25 | Bordi del periodo (discrezione) | Nel rapporto: prima del primo stacco "non simulato"; dopo l'ultimo stacco è lacuna se c'è un ciclo non finito o un buco nei dati | Sono tratti in cui i prelievi non si conoscono: non vanno trattati come "nessun prelievo" | - |
| 26 | Orari nei test (discrezione) | Nei test restano alcuni orari generici; i valori più specifici (un orario dei timer, una città) sono stati sostituiti con valori inventati | Un orario generico da solo non identifica niente | Max preferisce togliere tutti gli orari dai test |
| 27 | Lingua degli errori (discrezione) | In italiano gli errori che un utente incontra subito (configurazione mancante, chiave assente nel Portachiavi); i messaggi di validazione dei singoli campi restano in inglese | Sono tanti e nominano campi JSON in inglese; tradurli tutti costa senza aiutare | Max vuole tutto in italiano |
| 28 | Autenticazione dell'API (discrezione) | In fase 1 basta l'ascolto solo locale, il controllo di Host, Origin e Sec-Fetch-Site; prima della fase 3 serve un token condiviso con l'app o un socket Unix in una cartella privata | In dry run un abuso tocca solo i dati ombra; in fase 3 comanderebbe un relè | - |
| 29 | Versione di Go | 1.27.5 e `make vuln` con govulncheck | La 1.27.4 ha 4 vulnerabilità raggiungibili nella libreria standard | - |
| 30 | Licenza | MIT, come termometri | Repo pubblico; dipendenze tutte permissive | Max preferisce un'altra licenza |
| 31 | Prelievi nelle lacune (discrezione) | Una lacuna chiusa da uno stacco diventa un solo prelievo, pari all'energia misurata meno le dispersioni, messo all'inizio della lacuna (caso peggiore per il serbatoio ombra); qualsiasi lacuna nel periodo simulato rende il confronto approssimato. Sostituisce la 24 per le lacune chiuse | Il totale prelevato è noto, solo i tempi no: scartarlo gonfiava il risparmio | Le docce fredde stimate nelle lacune lunghe risultano troppe |
| 32 | Decisione su dati vecchi (discrezione) | Se l'ultima lettura della presa è più vecchia di 3 intervalli di lettura, il serbatoio ombra viene raffreddato fino ad adesso, la decisione è segnata come vecchia e non viene salvata | Una decisione su uno stato vecchio non va confusa con una nuova; in fase 3 comanderebbe la presa | - |
| 33 | Termine di paragone del risparmio (discrezione) | Il risparmio si misura contro lo scaldabagno sempre acceso simulato con lo stesso modello e gli stessi prelievi; il consumo vero resta come controllo e la differenza è l'errore del modello | Con le dispersioni vere diverse da quelle del modello (54-73 W contro 60), la differenza finiva contata come risparmio | - |
| 34 | Banda del termostato | Lo scaldabagno sempre acceso simulato riparte solo quando il serbatoio scende della banda del termostato (`tank.thermostat_band_k`); il rapporto mostra anche la banda stimata dai cicli di sole dispersioni. Valore vero in configurazione: quello stimato dai dati (2,0 K su 9 cicli al 19/12) | Senza banda la simulazione stava sempre a 90 °C, esagerava le dispersioni del termine di paragone e gonfiava il risparmio di circa il 4% | La stima cambia con più dati |

## Architettura (fase 1)

Modulo `github.com/maroffo/acquacalda`, Go 1.27. Un solo eseguibile `acquacalda` con sottocomandi.

| Pacchetto | Responsabilità | Effetti collaterali |
|---|---|---|
| `internal/config` | Legge e valida il file JSON di configurazione (predefinito `~/Library/Application Support/acquacalda/config.json`). Il repo contiene solo `config.example.json` con valori finti | file |
| `internal/meross` | Client HTTP firmato: stato acceso/spento, potenza/tensione/corrente (convertite in W, V, A), comando acceso/spento (`ToggleX` `SET`, usato solo in fase 3). Chiave dal Portachiavi con `security find-generic-password -s <servizio> -w` | rete, processo |
| `internal/store` | SQLite del servizio: campioni, eventi del calendario ricevuti, accensioni manuali, impostazioni, decisioni, errori. Importa i campioni del registratore Python | file |
| `internal/termometri` | Lettura in sola lettura del database di termometri: temperatura esterna a un istante, ore di meteo (nuvole, pioggia) in un intervallo | file |
| `internal/tank` | Modello termico del serbatoio, funzioni pure | nessuno |
| `internal/schedule` | Dalle fasce, dall'interruttore "A casa" e dagli eventi del calendario: quante docce servono a ogni istante, funzioni pure | nessuno |
| `internal/policy` | Decide acceso o spento a un istante, con il motivo, funzioni pure | nessuno |
| `internal/cycles` | Ricava i cicli di riscaldamento dai campioni, stima i prelievi dai cicli a presa sempre accesa, funzioni pure | nessuno |
| `internal/shadow` | Simulazione del serbatoio ombra comandato dalla politica, con i prelievi stimati; rapporto su docce fredde, energia ed euro | nessuno |
| `internal/api` | Server HTTP JSON su 127.0.0.1 | rete |
| `cmd/acquacalda` | Sottocomandi `run`, `import-logger`, `import-calendar`, `replay` | tutti |

### Modello del serbatoio (`internal/tank`)

Lo stato è la temperatura media stimata del serbatoio `T` (°C).

- Capacità: `C = litri × 1,163` Wh/K (80 L: 93 Wh/K).
- Riscaldamento: `T += P·dt / C`, con la potenza misurata dalla presa (o quella nominale in simulazione), finché `T < T_stacco`.
- Dispersioni: `T -= k·(T − T_ambiente)·dt / C`, con `k` ricavato dalle dispersioni misurate a 90 °C (60 W con ambiente a 18 °C: `k ≈ 0,83` W/K).
- Stacco del termostato: quando la resistenza si ferma con la presa accesa, `T := T_stacco` (90 °C). È la ricalibrazione.
- Prelievo di energia `E`: `T -= E / C`, mai sotto la temperatura dell'acqua in entrata.
- Docce disponibili: `N = C·(T − T_in)·η / E_doccia(T_in)`, con `E_doccia = litri_doccia × 1,163 × (38 − T_in)` e `η` frazione utile; `N = 0` se `T < 40`.
- Temperatura per N docce: l'inverso, usato dalla politica.
- Tempo per scaldare da `T1` a `T2`: `(T2 − T1)·C / P_nominale`, più il margine.

### Fabbisogno (`internal/schedule`)

`Floor(t)` = docce che devono essere pronte all'istante `t`:

1. Evento "Vacanza" che copre `t`: 0.
2. Fascia notturna: 0.
3. Fascia diurna nei giorni configurati, se "A casa" è spento: 0. Se quel giorno c'è un allenamento che finisce dopo la fine della fascia (e prima dell'inizio della fascia notturna), la fascia finisce alla fine del primo allenamento.
4. Altrimenti 2, oppure 1 se un evento "<Nome> a ..." con un nome configurato copre `t`.

Gli eventi arrivano già classificati dall'API o dal file importato: titolo, inizio, fine. La classificazione
(parole chiave degli allenamenti, nomi delle persone, titolo "Vacanza") sta nella configurazione.

### Politica (`internal/policy`)

A ogni istante, in quest'ordine:

1. **Accensione a mano attiva** (dal telefono fuori dagli orari dei timer, o "scalda adesso"): acceso fino alla scadenza (2 ore).
2. **Carica piena settimanale** (giorno e ora in configurazione): acceso fino allo stacco del termostato, al massimo 8 ore.
3. **Temperatura richiesta adesso**: `T_req = max su t in [adesso, adesso + 24 h] di ( T_per(Floor(t), T_in) − (t − adesso)·P/C )`, campionando ogni 5 minuti. Copre insieme il minimo di adesso e il preriscaldamento prima della fine di una fascia.
4. Isteresi: si accende se `T < T_req`; una volta acceso resta acceso finché `T ≥ T_req + 3 K` o il termostato stacca. Spento altrimenti.
5. Timer di protezione: un'accensione che non viene dal servizio entro ±3 minuti da un orario dei timer è il timer; fuori da quella finestra è un'accensione a mano.

`T_in` è la temperatura esterna più recente dal database di termometri; se manca, un valore prudente di configurazione (5 °C).

### Dry run e serbatoio ombra (`internal/cycles`, `internal/shadow`)

Finché lo scaldabagno resta sempre acceso, tutti i prelievi si vedono: ogni ciclo di riscaldamento che
finisce con lo stacco restituisce i prelievi più le dispersioni dall'ultimo stacco.

- Prelievo stimato di un ciclo = energia del ciclo − dispersioni del modello dall'ultimo stacco (mai negativo), collocato 2 minuti prima dell'inizio del ciclo.
- Il serbatoio ombra parte pieno al primo stacco del termostato e avanza a passi di 1 minuto: dispersioni, prelievi stimati, e la resistenza ombra accesa o spenta secondo la politica.
- Una **doccia fredda** è un prelievo che trova nel serbatoio ombra meno energia utile di quella prelevata.
- Il rapporto dice: energia vera e ombra, euro, risparmio, docce fredde (con orario), minuti fuori dalle fasce con meno docce del necessario.
- `acquacalda replay --from --to` calcola il rapporto su un periodo; `acquacalda run` lo ricalcola ogni 5 minuti e lo espone nell'API con la decisione di adesso.

### API (`internal/api`, solo 127.0.0.1)

| Metodo | Percorso | Contenuto |
|---|---|---|
| GET | `/v1/status` | modalità, stato della presa, potenza, temperatura e docce stimate (ombra), docce richieste adesso, decisione di adesso con il motivo, kWh ed euro di oggi |
| GET | `/v1/cycles?from&to` | cicli con inizio, fine, durata, kWh, euro, pausa prima, prelievo stimato |
| GET | `/v1/series?from&to&step` | potenza, temperatura esterna, nuvole, pioggia, temperatura ombra, presa ombra |
| GET | `/v1/report?from&to` | rapporto del dry run |
| PUT | `/v1/calendar` | eventi di un intervallo (sostituisce quelli salvati in quell'intervallo) |
| PUT | `/v1/settings/at-home` | `{"on": true}` |
| POST | `/v1/heat-now` | accensione a mano per 2 ore (in dry run vale per l'ombra) |

## Progress

- [x] 1. (19/12) Scheletro del repo: `go.mod`, `Makefile` (`check` = gofmt, go vet, golangci-lint, test; `build`), README in italiano, `config.example.json`. Risultato: `make check` verde.
- [x] 2. (19/12, campioni reali verificati al punto 7) `internal/meross` e `internal/config`. Risultato: test con un server finto che verifica la firma; con la presa vera, `acquacalda run` salva un campione ogni 30 secondi.
- [x] 3. (19/12: 5.873 campioni importati, seconda importazione 0) `internal/store` e importazione. Risultato: `acquacalda import-logger <db>` importa tutti i campioni del registratore (oltre 5.000 al 19/12) e ripetere l'importazione non crea doppioni.
- [x] 4. (19/12) `internal/termometri`. Risultato: test su un database finto; sul database vero restituisce la temperatura esterna di un'ora data.
- [x] 5. (19/12: 18 cicli veri, stessi orari e kWh della tabella) `internal/tank`, `internal/schedule`, `internal/policy`, `internal/cycles`, `internal/shadow` con test a tabella. Risultato: i cicli ricavati dai dati veri coincidono con la tabella del documento di ricerca.
- [x] 6. (19/12: 45,9 ore simulate, 0 docce fredde, risparmio a parità di serbatoio finale 1,13 kWh, 14,2%) `acquacalda replay`. Risultato: rapporto sul periodo dal 17/12 con energia, euro, docce fredde.
- [x] 7. (19/12: 25 s sulla presa vera, `/v1/status` risponde, nessun comando inviato) `internal/api` e `acquacalda run` in dry run. Risultato: `curl 127.0.0.1:8765/v1/status` restituisce la decisione di adesso; la presa non riceve mai comandi.
- [x] 8. (19/12: solo esempio, non installato) Agente launchd di esempio in `packaging/`. Installazione solo dopo il via di Max.
- [x] 9. (19/12: 1 critico, 18 importanti, 21 minori; corretti tutti tranne 3 minori rimandati in tech-debt) Primo giro di revisione: correggere i problemi critici e importanti (dipendenze, privacy, lacune nel risparmio, decisione su dati vecchi, documentazione).
- [x] 10. (19/12: ramo ridotto a un solo commit, controllo su `git log -p` pulito) Prima del primo push: riscrivere la storia del ramo (unire i commit) perché il primo commit contiene un valore della configurazione vera in un test. Controllo: `git log -p` non deve contenere orari dei timer veri né la tabella con date e orari delle misure.
- [x] 9b. (19/12: secondo giro, 0 critici, 6 importanti, 14 minori, tutti corretti) Revisione delle parti non coperte e dei riferimenti rimasti indietro; risparmio misurato contro lo scaldabagno sempre acceso simulato: 1,13 kWh su 47,6 ore (13,7%), errore del modello sui dati veri -0,4%.
- [x] 9c. (19/12: terzo giro mirato chiesto da Max, 1 importante e 1 minore, corretti) Banda del termostato nel termine di paragone; con 2,0 K errore del modello circa 0, risparmio circa 13,7%.
- [x] 11. (19/12: repo pubblico maroffo/acquacalda, pull request #1 verso main; il merge resta a Max) Pubblicazione su GitHub e pull request.
- [ ] 12. Rifare il secondo parere indipendente quando Docker funziona.
- [x] 13. (19/12: agente `local.acquacalda` installato, eseguibile in ~/bin, banda 2,0 K nella configurazione vera) Installare l'agente launchd in dry run.

Prossima azione: merge della pull request #1 (Max); piano della fase 2 in `quality_reports/plans/active/2026-12-19_acquacalda-app.md`.

## Verifica

- Test unitari per ogni pacchetto; test di integrazione per store, importazione e `replay` su un database di prova; test end-to-end che compila l'eseguibile, esegue `replay` su un database di prova e controlla il rapporto.
- In dry run nessuna chiamata `SET` deve partire: un test lo verifica con il server finto della presa.

## Rischi

- **Stima del serbatoio**: con la sola presa, i prelievi a presa spenta non si vedono. In dry run non è un problema (la presa resta accesa), in fase 3 sì: il rapporto del dry run serve a misurare quanto margine serve.
- **Frazione utile** (`η`): non misurabile con la sola presa. Valore prudente, da rivedere con le docce fredde del dry run.
- **Dispersioni di giorno più alte che di notte**: non spiegate. Il modello usa un solo `k`; il rapporto mostrerà l'errore.
- **Repo pubblico**: nessun dato personale nel codice, nei test, nei documenti e nei commit.

## Budget

| Limite | Valore |
|---|---|
| Giri di correzione (revisione e prova con Max) | 5, poi si chiede a Max |
| Agenti che scrivono in parallelo | 3 |
| Agenti in tutta la fase 1 | 14 (alzato da 12 il 19/12: Max ha chiesto un terzo giro di revisione mirato sulle correzioni del secondo) |
| Prova minima per chiudere | `make check` e il test end-to-end verdi dopo l'ultima modifica |

## Surprises & Discoveries

- 2026-12-19: il secondo parere indipendente (Gemini in Docker) non è partito: il motore di Docker Desktop risponde 500 a ogni richiesta. Al suo posto, revisione critica fatta da Claude: righe 22-24 delle decisioni. Da rifare quando Docker funziona.
- 2026-12-19: il comando `obsidian` risponde "Vault not found": niente copia del piano nel vault, il registro della sessione va in `quality_reports/session_logs/`.
- 2026-12-19: nel serbatoio ombra, contare 1240 W per ogni minuto "acceso" a serbatoio pieno avrebbe dato circa 30 kWh al giorno invece di circa 1,4: l'energia ombra conta solo il calore davvero assorbito (fino allo stacco).
- 2026-12-19: un test usava per caso un orario uguale a uno dei timer veri: sostituito con un orario inventato. Resta nel primo commit locale (non pubblicato): vedi punto 10 del lavoro.
- 2026-12-19: il primo `replay` dava un risparmio del 49,5%: confrontava il serbatoio ombra finito a circa 57 °C con quello vero finito pieno, contando come risparmio circa 3 kWh di calore solo prelevato dalla riserva. Il confronto va fatto a parità di serbatoio finale.
- 2026-12-19: in `~/go/bin` c'è un golangci-lint compilato con Go 1.26 che, se viene prima nel PATH, rifiuta il modulo a Go 1.27.5; quello di Homebrew funziona. `make vuln` trova govulncheck anche fuori dal PATH.
- 2026-12-19: il secondo giro di revisione ha mostrato che i dati sintetici dei test usano lo stesso modello del servizio, quindi il risparmio non era mai stato provato con dispersioni diverse da quelle del modello: con 73 W veri contro 60 del modello il risparmio di una giornata di vacanza triplicava. Da qui la decisione 33.
- 2026-12-19: il limite di 12 agenti della fase 1 è stato raggiunto con il secondo giro di revisione; le correzioni del secondo giro le fa l'agente di integrazione già attivo. Un terzo giro di revisione indipendente richiede di alzare il limite (chiedere a Max).

## Outcomes & Retrospective

(da compilare alla chiusura)
