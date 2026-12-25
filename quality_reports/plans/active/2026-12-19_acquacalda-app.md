# ABOUTME: Living ExecPlan for acquacalda phase 2: the SwiftUI macOS app that shows the service's state and charts
# ABOUTME: Menu bar status, charts with weather and calendar, controls, alerts, and the calendar bridge to the service

# acquacalda, fase 2: app per macOS

Stato: **implementato, in attesa di revisione**. Si appoggia al servizio della fase 1 (piano
`2026-12-19_acquacalda.md`, pull request #1). Ramo `feat/swiftui-app`, che parte da `feat/dry-run-service`.

## Obiettivo

Un'app nella barra dei menu che mostra a colpo d'occhio se l'acqua calda è pronta, e una finestra con
i grafici che servono a giudicare le decisioni del servizio. L'app legge il calendario iCloud e lo passa
al servizio, che con Go non può leggerlo.

## Decisioni

Tabella in sola aggiunta.

| # | Decisione | Scelta | Motivo | Da rivedere se |
|---|---|---|---|---|
| 1 | Dove e come | Cartella `app/` nello stesso repository, pacchetto Swift (SwiftPM) | Scelta di Max | - |
| 2 | Barra dei menu | Icona della doccia e temperatura stimata del serbatoio | Scelta di Max | - |
| 3 | Grafici | Potenza con temperatura esterna e meteo; serbatoio ombra (stimata e richiesta, fasce di risparmio evidenziate); eventi del calendario come bande sullo stesso asse del tempo; costi per giorno (veri e simulati, risparmio) | Scelta di Max | - |
| 4 | Calendario | L'app legge il calendario "Family" con EventKit e passa al servizio 30 giorni in avanti ogni ora, e subito quando il calendario cambia | Scelta di Max (30 giorni, ogni ora); l'aggiornamento al cambiamento è a discrezione | - |
| 5 | Comandi (dalla fase 1) | Interruttore "A casa", pulsante "scalda adesso" (2 ore), avvisi, costi | Decisione 14 della fase 1 | - |
| 6 | Pacchetto dell'app (discrezione) | SwiftPM non crea un `.app`: uno script `app/build-app.sh` compila con `swift build -c release`, monta il bundle con `Info.plist` (`LSUIElement`, testo per il permesso del calendario) e lo firma ad hoc come termometri | Serve un bundle vero per il permesso del calendario e per l'icona nella barra | - |
| 7 | macOS minimo (discrezione) | macOS 14 | `requestFullAccessToEvents` di EventKit c'è da macOS 14; il Mac di casa è molto più recente | Serve un Mac più vecchio |
| 8 | Grafici sovrapposti (discrezione) | Mai due scale sullo stesso grafico: grafici uno sopra l'altro con lo stesso asse del tempo; la barra dei controlli sopra i grafici; righe sottili, etichette dirette, tabella dei valori disponibile | Leggibilità (guida dataviz) | - |
| 9 | Aggiunte al servizio (discrezione) | `GET /v1/series` aggiunge temperatura richiesta e docce richieste (per evidenziare le fasce); nuovo `GET /v1/daily` con kWh ed euro per giorno (vero, ombra, sempre acceso simulato, risparmio) | I grafici 2 e 4 non hanno oggi i dati | - |
| 10 | Avvisi (discrezione) | Notifiche di sistema quando il servizio non risponde da 5 minuti, quando la decisione è "vecchia" (presa non letta), quando fuori dalle fasce ci sono meno docce del richiesto da 15 minuti; una sola notifica per episodio | Decisione 14 della fase 1; evitare raffiche | - |
| 11 | Aggiornamento (discrezione) | Stato ogni 30 secondi; grafici al momento dell'apertura e ogni 5 minuti con la finestra aperta | Le letture della presa sono ogni 30 secondi | - |
| 12 | macOS minimo | macOS 27.3, la versione del Mac di casa (`.macOS("27.3")` in Package.swift); sostituisce la 7 | Scelta di Max: API più nuove senza controlli di disponibilità | Serve su un Mac più vecchio |
| 13 | Apertura all'accesso | Interruttore "Apri all'accesso" nel menu, con SMAppService, acceso di default | Scelta di Max | - |
| 14 | Chi sviluppa | Codex, a partire da questo piano e dal prompt di passaggio; Claude ha fatto piano e decisioni | Token di Claude in esaurimento | - |
| 15 | Energia giornaliera | Mezzanotte locale, valori mancanti nulli, anche `shadow_eur` | Il risparmio considera la variazione della differenza di calore accumulato, così la somma coincide con il rapporto | Cambia il modello |
| 16 | Compilazione con SDK 27.0 | SwiftPM con `--build-system native` e percorso di Testing dei Command Line Tools | Conserva il minimo 27.3 senza installazioni | SDK aggiornato |
| 17 | A casa | Memorizzare l’ultimo valore confermato dal servizio | Lo stato non riporta l’interruttore | Viene aggiunta una lettura |
| 18 | Storico di 30 giorni | Integrare l’inizio della serie con il rapporto richiesto per il periodo | La cache copre al massimo sette giorni | Il servizio estende la cache |
| 19 | Calendario | Preferenza per identificativo, Family solo se univoco al primo uso | Evitare sostituzioni accidentali se un calendario scompare | Si supportano più calendari |
| 20 | Episodi | Una lettura ignota interrompe il conteggio del deficit senza riarmare un avviso già spedito | Evita nuovi avvisi dopo un’interruzione breve | Cambiano le regole |
| 21 | Verifica visiva | Acquisire le viste SwiftUI in una finestra di prova privata con dati locali ed eventi sintetici | macOS non permette la cattura diretta delle finestre in questa sessione | Disponibile il permesso di cattura |
| 22 | A casa con scadenza | Leggere lo stato dal servizio al posto della preferenza locale della decisione 17. Accettare un ultimo giorno facoltativo e incluso. | Il menu riflette anche le modifiche da altri client e la fine automatica. | - |
| 23 | Ritorno al programma ordinario | Salvare nello stesso aggiornamento l’attivazione e una disattivazione alla mezzanotte locale successiva. | Lo storico e la previsione condividono la scadenza anche a servizio fermo, senza un timer nell’app. | - |
| 24 | Ho fatto una doccia | Sottrarre subito il calore di 40, 65 o 85 L di acqua miscelata, secondo la scelta nel menu. Correggere la stima al prossimo stacco fisico. | Il recupero segue la riserva prevista senza cambiare le prenotazioni. Lo stacco e il totale precedente proteggono dai doppi invii. | - |
| 25 | Prova reale a tempo | Mostrare fase, scadenza, stato del relè e comando di arresto con conferma. | Distinguere il programma richiesto dall’alimentazione reale e consentire il ritorno al termostato. | - |

## Architettura

| Parte | Cosa fa |
|---|---|
| `app/Package.swift` | Eseguibile `Acquacalda` e libreria `AcquacaldaCore` (macOS 27.3) |
| `AcquacaldaCore` | Client dell'API (`URLSession`, decodifica JSON con i valori nulli), modelli, regole degli avvisi, conversione degli eventi EventKit nel formato di `PUT /v1/calendar`: tutto testabile senza interfaccia |
| `Acquacalda` | `MenuBarExtra` con icona e temperatura, menu con stato, "A casa", "scalda adesso", "Apri all'accesso", apertura della finestra; finestra con i quattro grafici (Swift Charts) e la scelta 24 ore / 7 giorni / 30 giorni; ponte del calendario; notifiche |
| Servizio Go | Le due aggiunte della decisione 9, con i test |

## Progress

- [x] 1. Servizio aggiornato e riavviato in dry run. Test Go verdi, stato non vecchio, campi della serie e giorni verificati via HTTP.
- [x] 2. Pacchetto e client pronti. Test Swift superati per JSON, richieste, vincoli del calendario e avvisi.
- [x] 3. Menu compilato, indicatori provati con i test. Menu verificato in una finestra di prova. Accensione manuale verificata nel test end-to-end con presa finta.
- [x] 4. Grafici e tabelle compilati. Test superati per intervalli mancanti, fasce, eventi sovrapposti e serie storica. Viste controllate a 24 ore e 7 giorni in chiaro e scuro, anche a 30 giorni.
- [x] 5. Ponte EventKit compilato e scelta del calendario coperta dai test. Dopo la richiesta di accesso del bundle, il conteggio in sola lettura ha confermato la presenza di eventi futuri.
- [x] 6. Avvisi collegati a UserNotifications. Soglie, interruzione e riarmo verificati con un orologio sintetico senza fermare il servizio.
- [x] 7. Bundle di rilascio firmato ad hoc e avviato da `app/dist`. Verificati il permesso e l’arrivo di eventi nel database locale. README aggiornato.
- [x] 8. Aggiunta la data facoltativa ad A casa. Verificati la modifica, la cancellazione, il riavvio e il ritorno al programma ordinario nella previsione.
- [x] 9. Aggiunta la segnalazione di una doccia appena fatta. Verificati la somma di più segnalazioni, la ripresa al riavvio e il conguaglio allo stacco.
- [x] 10. Collegati il menu e i comandi alla prova di 15 giorni. Verificati lo stato di attesa e la presentazione della scadenza.

## Verifica

`make check` per il Go; `swift build` e `swift test` per l'app; prova dal vivo dell'app con schermate dei grafici
prima di dichiararla finita.

## Rischi

- Permesso del calendario: un eseguibile senza bundle non lo ottiene; serve il bundle firmato (decisione 6).
- Il servizio gira in dry run: "scalda adesso" cambia solo la simulazione, e l'app deve dirlo.

## Budget

| Limite | Valore |
|---|---|
| Giri di correzione | 5 |
| Agenti che scrivono in parallelo | 2 (servizio e app hanno file separati) |
| Agenti in tutta la fase 2 | 10 |
| Prova minima per chiudere | `make check`, `swift test`, app provata dal vivo |

## Surprises & Discoveries

- La modalità di base rimane dry run durante l’attesa. Per mostrare correttamente la prova e permetterne l’annullamento prima del primo comando occorre leggere anche la fase.

- Una segnalazione può arrivare mentre il servizio calcola la decisione o chiude il ciclo. Il totale segnalato e i litri già conteggiati vanno salvati separatamente. Se il serbatoio raggiunge la temperatura di ingresso, si corregge solo il calore effettivamente sottratto.

- Il registro delle impostazioni supporta già una disattivazione futura. Quando cambia la durata, il servizio sostituisce la scadenza e conserva le righe precedenti al comando. I test coprono anche le giornate di 23 e 25 ore.

- Un passo può attraversare la mezzanotte. Si divide il calore effettivo senza spostare il passo della politica. Il contatore comprende anche il tratto prima del primo stacco.
- Il motore predefinito di SwiftPM rifiuta il minimo 27.3 con questo SDK. Il motore nativo accetta il minimo e i test funzionano indicando il framework già presente.
- Il valore di A casa può divergere se modificato con un altro client. Al primo avvio viene mostrato spento senza inviare scritture.
- Il rapporto storico contiene il numero di docce ma non il motivo. Per i punti precedenti alla cache la tabella indica n.d. Il meteo di Termometri è già espresso in percentuale per le nuvole.
- Non esiste un GET degli eventi. Per le bande si interroga EventKit sul passato e per l’invio si verifica il conteggio nella risposta del PUT.
- Gli avvisi possono maturare mentre si attende il permesso. Restano in attesa fino alla risposta e vengono scartati se il problema si risolve.
- La cattura dello schermo e l’automazione tramite Accessibilità sono state negate. Verificati separatamente l’avvio del bundle e il disegno delle viste. Nessuna immagine nel repository.
- Una prova in sola lettura ha confrontato il rapporto con valutazioni limitate ai campioni disponibili a ogni istante. Lo stacco che rivela un prelievo può arrivare dopo il recupero della riserva ombra. Il deficit storico può quindi sfuggire all’avviso basato sullo stato corrente. Il README ora spiega questo limite e l’arrotondamento del valore in barra.

## Outcomes & Retrospective

Il servizio aggiornato risponde in dry run. L’app legge lo stato e i grafici, invia gli eventi del calendario
scelto e offre i comandi della simulazione. La verifica di `make check`, `make test-e2e` e `make vuln` è riuscita.
Compilazione Swift, 11 test, compilazione di rilascio e verifica della firma riusciti con il motore nativo.

Le immagini delle viste non mostrano sovrapposizioni o assi tagliati. I dati dei costi dipendono dal primo
stacco nel periodo scelto, mentre il grafico del serbatoio usa la cache recente. La distinzione è nel README.
La prova non ha registrato l’app tra gli elementi di login e non ha interrotto la raccolta per generare una
notifica reale. Restano da verificare la consegna di una notifica di sistema e l’apertura al login.
Nessuna modifica alla politica o al comando della presa. Il merge resta al proprietario.


### A casa con scadenza

Il servizio espone lo stato corrente e accetta ancora il comando senza data.
Superati `make check`, `make test-e2e`, `make vuln` e 24 test Swift con il
motore nativo. Verificati la firma del bundle, il menu chiaro e il calendario
scuro in una finestra di prova privata. Il confronto delle previsioni prima
e dopo l’attivazione ha confermato il ripristino della riserva diurna e il
mantenimento del risparmio notturno. La scadenza è stata verificata con
orologi sintetici. Nessun comando alla presa.

### Ho fatto una doccia

Il menu mostra l’ultimo stacco e il totale provvisorio. La prova con presa
simulata ha verificato la nuova stima e il rifiuto di un invio ripetuto.
Verificati anche i casi di riserva sufficiente e di stacco prima del ricalcolo.
Superati i controlli Go e 25 test Swift. Verificati la firma e l’avvio
del bundle e, con dati sintetici, il menu chiaro e la scelta dei litri in
modalità scura. Il servizio aggiornato risponde in dry run. Nessuna doccia
di prova registrata sul servizio locale e nessun comando alla presa.

### Prova reale

Il menu distingue l’attesa, il controllo attivo, la sospensione e la fine
della prova. Verificati in una finestra privata il menu chiaro in attesa e
il menu scuro in attività. Superati 26 test Swift. I dati della prova sono
trattati nel [piano della fase 3](2026-12-20_acquacalda-fase-3.md).
