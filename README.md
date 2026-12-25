# ABOUTME: What acquacalda is, its status, requirements, build, configuration, usage, API, glossary and privacy (in Italian)
# ABOUTME: Entry point for anyone who clones the repository

# Acquacalda

Servizio per macOS che decide quando scaldare uno scaldabagno elettrico collegato a una
presa Meross MSS210P, in modo da avere sempre almeno due docce pronte scaldando il meno
possibile.

- Legge dalla presa stato e potenza con l’API locale firmata, senza cloud.
- Stima la temperatura del serbatoio con un modello termico, senza sonde.
- Tiene conto delle fasce di risparmio, del calendario (allenamenti, vacanze, persone
  fuori casa) e della temperatura esterna.
- Legge temperatura esterna e meteo dal database di Termometri, in sola lettura.
- Espone un’API HTTP JSON solo su 127.0.0.1.

## Stato

Il servizio parte in **dry run**. Raccoglie i dati e calcola le decisioni
senza comandare la presa. L’app mostra la stima del serbatoio simulato.
Una [prova di 15 giorni](#prova-di-15-giorni) autorizzata esplicitamente
permette al servizio di accendere e spegnere la presa reale.

La [preparazione della fase 3](quality_reports/plans/active/2026-12-20_acquacalda-fase-3.md)
confronta una presa virtuale con una sonda ideale e simula guasti e riavvii.
Per ripetere le prove senza accedere all’impianto esegui
`go test -count=1 -v ./internal/engine -run '^TestPhase3'`.

## Requisiti

- macOS e Go 1.27.5 o successivo; per `make check` anche golangci-lint 2, per `make vuln`
  anche govulncheck (`go install golang.org/x/vuln/cmd/govulncheck@latest`).
- Una presa Meross MSS210P con misura della potenza, raggiungibile nella rete locale.
- La chiave Meross nel Portachiavi di macOS (vedi sotto).
- Facoltativo: Termometri con un sensore esterno, usato come stima della temperatura
  dell’acqua in entrata (vedi sotto).

### La chiave Meross

La presa accetta richieste locali solo se sono firmate: ogni richiesta porta una firma
calcolata da un identificativo, dall’ora e dalla chiave dell’account Meross a cui la presa
è associata. È la chiave dell’account, non la password. Il servizio la legge dal
Portachiavi di macOS, nel servizio indicato da `plug.keychain_service`, e non la scrive
mai nei file, nei log o nei messaggi di errore.

Per salvarla:

```sh
security add-generic-password -s meross-local-key -a acquacalda -w
```

Il comando chiede la chiave senza mostrarla e senza lasciarla nella cronologia della shell.
Per controllare che ci sia, senza stamparla:

```sh
security find-generic-password -s meross-local-key
```

Se manca, `acquacalda run` si ferma e indica il comando da usare.

### Termometri (facoltativo)

Se Termometri registra un sensore esterno, il servizio usa la sua temperatura come stima
dell’acqua in entrata (il tubo è all’esterno). Senza Termometri i campi
`termometri.database` e `termometri.outdoor_sensor_id` vanno comunque compilati: basta un
percorso qualsiasi e un identificativo segnaposto. All’avvio il servizio avvisa che non
trova il database e usa `termometri.fallback_inlet_c`.

## Compilazione

```sh
make build      # crea bin/acquacalda
make check      # formattazione, go vet, golangci-lint e test con il race detector
make test-e2e   # compila l'eseguibile e lo prova su database di esempio (replay e run)
make vuln       # vulnerabilità note nelle dipendenze e nella libreria standard (govulncheck)
```

Per installarlo dove lo cerca l’esempio di launchd:

```sh
mkdir -p ~/bin && cp bin/acquacalda ~/bin/
```

## App per macOS

Servono macOS 27.3 o successivo, Swift 6.2 o successivo con Swift Charts e il servizio
in esecuzione sulla porta locale predefinita (8765). Aggiorna insieme servizio
e app. Al primo avvio del servizio viene creato il [token API](#api) che l’app
legge automaticamente. Esegui questi comandi dalla radice del repository.

```sh
cd app
swift build
swift test
./build-app.sh
open dist/Acquacalda.app
```

Con i Command Line Tools e l’SDK 27.0, il motore predefinito di SwiftPM rifiuta il
minimo 27.3. Per la compilazione di rilascio lo script seleziona automaticamente il
motore nativo. In questo ambiente compila e prova il pacchetto con i comandi seguenti.

```sh
swift build --build-system native
frameworks="$(xcode-select -p)/Library/Developer/Frameworks"
swift test --build-system native --disable-xctest \
  -Xswiftc -F -Xswiftc "$frameworks" \
  -Xlinker -F -Xlinker "$frameworks" -Xlinker -rpath -Xlinker "$frameworks"
```

Lo script firma il bundle ad hoc e lo lascia in `app/dist`. Apri il bundle per
ottenere i permessi di macOS. L’app compare nella barra dei menu con una doccia e
la **temperatura stimata del serbatoio** arrotondata al grado più vicino
(`evaluation.decision.tank_c`). Il serbatoio reale è privo di sonda. L’app legge
lo stato ogni 30 secondi.

In dry run, al primo avvio il servizio parte dall’ultimo stacco del termostato osservato negli
ultimi sette giorni. Da lì tiene conto delle dispersioni, del riscaldamento deciso
in dry run e dei prelievi stimati allo stacco successivo. Ai riavvii riprende dalla
stima salvata, se risale al massimo a sette giorni prima. Altrimenti cerca di nuovo uno
stacco recente. In assenza di entrambi l’app attende il primo stacco utile.

Il grafico ricostruisce invece lo storico. Può collocare un prelievo prima del
momento in cui il servizio lo ha scoperto e simulare un riscaldamento anticipato.
Per questo la temperatura alla fine del grafico può differire da quella in barra.

Un orologio segnala una decisione vecchia, un triangolo indica docce insufficienti.
Il lucchetto segnala un token mancante, illeggibile o rifiutato dal servizio.
Il punto interrogativo indica una **riserva incerta**. Il menu ne spiega il motivo
e mostra solo le docce richieste finché la stima non torna attendibile.

- **A casa** sospende il risparmio diurno, compreso il prolungamento per gli
  allenamenti. Restano valide le regole per la notte, le assenze e le modifiche
  alle docce. L’interruttore attiva la modalità senza scadenza.
  Con **Fino al…** puoi attivarla direttamente per un periodo o modificare la
  data. Seleziona l’ultimo giorno incluso e premi **Conferma**. Il programma
  ordinario riprende alla mezzanotte locale successiva anche se l’app è chiusa.
  Spegni l’interruttore per terminare prima, oppure scegli **Mantieni A casa
  senza scadenza** per togliere il limite. Il menu legge lo stato dal servizio.
- **Ho fatto una doccia** registra il consumo appena avvenuto e aggiorna la
  riserva stimata. Scegli la quantità di acqua miscelata usata per la doccia.
- **Gestisci docce** mostra le fasce di oggi e domani. Puoi posticipare o
  annullare una doccia programmata, ripristinarla oppure chiedere docce extra.
- **Previsioni · 24 ore** mostra temperatura, riserva, accensioni e spesa
  simulate a partire dalla stima corrente.
- **Scalda adesso** richiede due ore di riscaldamento. Durante la prova
  attiva il comando può accendere la presa. In dry run agisce sul simulatore.
- **Apri all’accesso** è attivo per impostazione predefinita. Se macOS richiede
  l’approvazione, controlla Elementi login nelle Impostazioni di Sistema.
- **Apri grafici** mostra potenza e meteo, serbatoio, calendario e costi per
  24 ore, 7 giorni o 30 giorni. I dati si aggiornano all’apertura e ogni 5 minuti
  con la finestra aperta. Passa il puntatore sui grafici per leggere i valori o
  scegli la tabella. Lo sfondo evidenzia i periodi senza docce richieste.
  La soglia richiesta può essere negativa se c’è ancora molto tempo per scaldare.
- **Esci** chiude l’app. Il servizio continua a funzionare con gli ultimi eventi ricevuti.

### Previsioni e confronto

Apri **Previsioni · 24 ore** per vedere il programma confermato. La finestra
indica la prima accensione prevista, il consumo e il costo delle prossime
24 ore. I grafici condividono l’asse del tempo. Passa il puntatore per leggere
i valori oppure scegli **Tabella** per vedere anche il motivo di ogni decisione.
La previsione si aggiorna ogni cinque minuti mentre la finestra è aperta,
alla conferma di un comando e dopo la sincronizzazione del calendario.

La simulazione mantiene costante la temperatura dell’acqua in ingresso e assume
che non ci siano altri prelievi. Una doccia programmata richiede una riserva.
Il simulatore non sottrae acqua a quell’ora perché non conosce il momento
e la quantità del prelievo. Il consumo previsto può quindi essere inferiore
a quello che si misurerà. Se la decisione è vecchia o la riserva è incerta,
l’app attende una nuova stima.

Da **Gestisci docce**, prepara una richiesta extra, un annullamento o un
posticipo e scegli **Confronta le prossime 24 ore** prima della conferma.
Il confronto resta fermo all’istante indicato nella finestra. **Programma**
e **Anteprima** partono dalla stessa stima. Il selettore permette di leggere
la riserva e la tabella di ciascuno. La differenza di costo è la spesa
dell’anteprima meno quella del programma durante queste 24 ore. Una modifica
che termina più tardi viene mostrata solo fino alla fine del grafico.
Il costo extra indicato nel menu copre invece il periodo fino alla scadenza
della richiesta. Anticipare il riscaldamento può aumentare la spesa nelle
prime ore lasciando invariato il totale della giornata.

Il confronto è in sola lettura. Per applicare la modifica al programma,
riapri il menu e conferma. **Torna al programma** mostra la previsione aggiornata.

### Ho fatto una doccia

Dal menu scegli **Ho fatto una doccia** e premi **Veloce** (40 L),
**Normale** (65 L) o **Lunga** (85 L). Il pulsante invia subito la segnalazione.
Controlla l’orario dell’ultimo stacco del termostato. Se la doccia risale
a prima dello stacco, il servizio ne ha già tenuto conto. Se ci sono state
più docce dopo lo stacco, segnalale una alla volta. Il menu mostra il totale
già segnalato.

Il servizio sottrae subito dalla stima il calore corrispondente ai litri
scelti. Il recupero segue il programma e può attendere se la
riserva è sufficiente. Le prenotazioni restano invariate. Per preparare
acqua in più per una doccia futura usa **Gestisci docce**.

La stima resta provvisoria fino al prossimo stacco del termostato. In dry run,
a quel punto il servizio sostituisce il consumo segnalato con quello ricostruito
dalle letture della presa, conservando il riscaldamento già simulato.
Durante la prova reale lo stacco riporta la stima alla temperatura di
carica configurata. Lo storico continua a usare le sole letture. Se il ciclo è in corso puoi
segnalare la doccia anche quando il menu indica una riserva incerta.

### Docce programmate

Apri **Gestisci docce** e scegli **Modifica** accanto alla fascia che ti
interessa. Ogni modifica riguarda una doccia, senza nomi. L’app mostra la
riserva prima e dopo la modifica. Per una fascia già iniziata la modifica
vale da adesso. Quando la riserva è continua, il menu divide la giornata
a mezzogiorno e a mezzanotte per tenere separate mattina e sera.

- **Annulla doccia** riduce di uno la riserva solo nella fascia scelta.
  Se erano previste due docce ne rimane una. Puoi ripetere l’operazione
  finché ci sono docce ordinarie nella fascia.
- **Posticipa** toglie una doccia dalla fascia originale e la aggiunge per
  due ore a partire dal nuovo orario, anche in fascia di risparmio.
  Scegli un orario dalla fine della fascia originale in poi, entro 48 ore
  da adesso. **Domani mattina** propone l’inizio della prima fascia mattutina
  disponibile nel programma di domani. L’anteprima mostra il totale al nuovo
  orario e segnala eventuali ritardi o incertezze. Se lo spostamento è
  impossibile, la riserva originale rimane intatta.
- **Ripristina** in **Modifiche attive** rimuove entrambi gli effetti di uno
  spostamento o revoca l’annullamento. Rimane disponibile fino alla scadenza,
  anche dopo il riavvio. Lo storico della simulazione conserva le decisioni
  già prese.

Il calendario resta invariato. Le modifiche sono indipendenti dalla prenotazione
extra e valgono anche durante la prova reale.

### Docce extra

Da **Gestisci docce** apri **Docce extra**. Scegli **+1 doccia** o **+2 docce**,
quindi **Subito** o **Per le…** per un orario nelle prossime 24 ore.
Il totale si calcola sommando le docce extra alla riserva prevista per l’ora scelta.
Per esempio, una doccia extra porta la riserva da due a tre oppure da zero a una
in fascia di risparmio. Se più tardi il programma normale richiede una riserva
maggiore, prevale quella. Il servizio può anticipare il riscaldamento
per raggiungere il totale in tempo.

**Conferma** salva un’unica richiesta che dura due ore dall’orario scelto.
**Sostituisci** la ricalcola e sostituisce quella precedente. **Annulla extra**
rimuove solo la prenotazione extra. La richiesta sopravvive ai riavvii.
L’orario di scadenza resta fisso anche se la riserva è pronta in ritardo.
La funzione è indipendente da **Scalda adesso**. Entrambe possono influire sulla presa durante la prova.

I minuti indicano il tempo di riscaldamento fino alla disponibilità prevista.
Il costo extra riguarda invece tutto il periodo da ora alla scadenza. È la
differenza positiva rispetto al programma senza prenotazione, assumendo che
la temperatura di ingresso resti costante e che non ci siano altri prelievi.
L’app segnala eventuali ritardi. Se il serbatoio non basta o la riserva non
sarebbe pronta prima della scadenza, non permette di confermare. Con una
decisione vecchia occorre attendere una nuova stima. Con riserva incerta
si può prenotare senza una previsione di tempo o costo.

### Calendario e avvisi

Al primo avvio macOS chiede l’accesso completo ai calendari. Scegli un calendario
nella finestra dei grafici. Se esiste un solo calendario chiamato “Family”, l’app
lo seleziona automaticamente. L’app legge gli eventi passati per disegnare le bande.
Invia al servizio locale solo titolo, inizio e fine degli eventi che si sovrappongono
ai prossimi 30 giorni, all’avvio, ogni ora e a ogni modifica. Il servizio li conserva
nel proprio database e sostituisce quelli del periodo a ogni invio.
**Sincronizza** ripete l’invio e mostra quanti eventi ha ricevuto il servizio.
Senza permesso restano disponibili gli altri grafici e i comandi.

Consenti le notifiche per ricevere un avviso per episodio quando il servizio non
risponde da 5 minuti, la decisione è vecchia o le docce pronte sono insufficienti
da 15 minuti consecutivi fuori dalle fasce di risparmio.

Per l’avviso sulle docce serve una stima aggiornata e attendibile.
Una lettura vecchia o incerta azzera il conteggio. Se l’avviso era
già partito, l’interruzione da sola non lo fa ripetere. Un deficit ricostruito
a posteriori nel rapporto non genera una notifica retroattiva.

### Come leggere i costi

Le barre mostrano il costo misurato, quello del serbatoio ombra e il risparmio
rispetto al sempre acceso simulato, a parità di calore finale. Ogni giorno locale
tiene conto della variazione di calore accumulato dalla mezzanotte precedente.
I giorni ai bordi possono essere parziali. Il consumo reale include tutte le letture
disponibili nel periodo. Come nel rapporto, la simulazione dei costi parte dal primo
stacco del termostato nel periodo scelto. Cambiando periodo può quindi cambiare anche
la stima di uno stesso giorno. La serie del serbatoio usa la valutazione più recente
e, per i dati più vecchi di una settimana, il rapporto storico.

## Configurazione

```sh
mkdir -p ~/Library/Application\ Support/acquacalda
cp config.example.json ~/Library/Application\ Support/acquacalda/config.json
```

Poi modifica il file: indirizzo della presa, identificativo del sensore esterno, fasce di
risparmio, timer della presa, nomi e parole chiave del calendario. Lascia `mode` a
`dry-run`. I percorsi possono iniziare con `~/`. L’indirizzo `listen` deve essere di
loopback (127.0.0.1, ::1 o localhost): il servizio rifiuta gli altri. All’avvio ogni
campo sbagliato viene segnalato per nome (i messaggi sui campi sono in inglese).

Il database del servizio è, se non indicato altrimenti:

```text
~/Library/Application Support/acquacalda/acquacalda.sqlite
```

### Campi della configurazione

Gli orari sono `HH:MM` sull’orologio locale; una fascia con la fine prima dell’inizio passa
la mezzanotte. I giorni sono `mon`, `tue`, `wed`, `thu`, `fri`, `sat`, `sun`.

| Campo | Significato | Unità | Esempio |
|---|---|---|---|
| `mode` | lasciare `dry-run` anche per la prova temporanea | | `dry-run` |
| `listen` | indirizzo dell’API, solo loopback | host:porta | `127.0.0.1:8765` |
| `database` | database del servizio | percorso | `~/Library/Application Support/acquacalda/acquacalda.sqlite` |
| `plug.host` | nome o indirizzo della presa nella rete locale | | `plug.local` |
| `plug.keychain_service` | servizio del Portachiavi con la chiave Meross | | `meross-local-key` |
| `plug.poll_seconds` | ogni quanto leggere la presa | s | `30` |
| `plug.timeout_seconds` | tempo massimo di una richiesta alla presa | s | `8` |
| `termometri.database` | database di Termometri, aperto in sola lettura | percorso | `~/Library/Application Support/Termometri/history.sqlite` |
| `termometri.outdoor_sensor_id` | identificativo del sensore esterno in Termometri | | un UUID |
| `termometri.fallback_inlet_c` | acqua in entrata quando manca il sensore (almeno 0, sotto `shower.mix_c`) | °C | `5` |
| `tank.liters` | volume del serbatoio | L | `80` |
| `tank.heater_w` | potenza della resistenza | W | `1240` |
| `tank.cutoff_c` | temperatura a cui il termostato stacca (serbatoio pieno) | °C | `90` |
| `tank.ambient_c` | aria attorno al serbatoio | °C | `18` |
| `tank.loss_w_at_cutoff` | dispersioni con il serbatoio allo stacco | W | `60` |
| `tank.usable_fraction` | frazione utile (vedi il glossario), sopra 0 e al massimo 1 | | `0.85` |
| `tank.thermostat_band_k` | banda del termostato (vedi il glossario), sopra 0 e sotto `tank.cutoff_c` meno `shower.mix_c`; il replay la stima dai dati | K | `2.5` |
| `shower.liters` | acqua miscelata per una doccia | L | `65` |
| `shower.mix_c` | temperatura della doccia | °C | `38` |
| `shower.min_useful_c` | sotto questa temperatura media il serbatoio non dà docce | °C | `40` |
| `shower.base_count` | docce da tenere pronte fuori dalle fasce di risparmio | docce | `2` |
| `schedule.night.start`, `.end` | fascia notturna, ogni giorno | HH:MM | `23:00`, `06:00` |
| `schedule.day.start`, `.end`, `.weekdays` | fascia diurna, nei giorni indicati, salvo “a casa” | HH:MM, giorni | `08:00`, `18:00`, `["mon", … "fri"]` |
| `schedule.weekly_full_charge.weekday`, `.start`, `.max_hours` | carica piena settimanale fino allo stacco | giorno, HH:MM, h | `sun`, `15:00`, `8` |
| `schedule.failsafe_timers` | orari dei timer della presa che la riaccendono | HH:MM | `["05:00", "12:00"]` |
| `schedule.failsafe_tolerance_minutes` | un’accensione così vicina a un timer è il timer | min | `3` |
| `schedule.manual_override_minutes` | durata di “scalda adesso” | min | `120` |
| `schedule.hysteresis_k` | una volta acceso, scalda fino a questo sopra il richiesto | K | `3` |
| `schedule.preheat_margin_minutes` | anticipo in più sul preriscaldamento | min | `10` |
| `schedule.horizon_hours` | quanto avanti guarda la decisione | h | `24` |
| `calendar.vacation_title` | un evento il cui titolo **inizia** con questo testo vuol dire tutti via: nessuna doccia richiesta | | `Vacanza` |
| `calendar.training_keywords` | un evento il cui titolo **contiene** una di queste parole è un allenamento: la fascia diurna si allunga fino alla fine del primo allenamento del giorno, se finisce dopo la fascia e prima della notte | | `["Allenamento"]` |
| `calendar.people` | un evento intitolato **“<Nome> a <luogo>”** con uno di questi nomi vuol dire che quella persona è via: basta una doccia | | `["Persona1"]` |
| `tariff_eur_per_kwh` | prezzo dell’energia, tutto compreso | €/kWh | `0.3325` |

Nei titoli del calendario maiuscole e minuscole non contano.

## Uso

```sh
bin/acquacalda import-logger ~/percorso/registratore.sqlite   # importa i campioni del vecchio registratore
bin/acquacalda import-calendar eventi.json                    # importa gli eventi del calendario
bin/acquacalda replay -from 2026-12-17 -to 2026-12-19         # rapporto del dry run su un periodo
bin/acquacalda run                                            # servizio con API locale
```

Ogni comando accetta `-config <file>`; senza, usa il file predefinito.

- `import-logger <db>` copia i campioni del registratore Python. Il file è aperto in sola
  lettura e ripetere l’importazione non crea doppioni. Il registratore usa il journal
  predefinito di SQLite e basta poter leggere il file; se invece il database è in modalità
  WAL, la sua cartella deve essere scrivibile, perché SQLite crea accanto al file i
  compagni `-wal` e `-shm` anche per leggere.
- `import-calendar <file.json>` legge `{"events":[{"title","start","end"}]}` con orari
  RFC 3339 e sostituisce gli eventi salvati fra il primo e l’ultimo istante del file.
- `replay [-from] [-to] [-json]` simula il serbatoio ombra sul periodo (predefinito: dal
  primo all’ultimo campione) e stampa cicli, prelievi stimati, energia vera, il sempre
  acceso simulato con la banda del termostato (configurata e stimata) e l’errore del
  modello, e per le frazioni utili 0,7, quella configurata e 1,0 l’energia ombra, gli
  euro, il risparmio, le docce fredde e i minuti con meno docce del richiesto; poi le
  lacune nei dati. Il risparmio è rispetto allo scaldabagno sempre acceso simulato con lo
  stesso modello, a parità di serbatoio finale; l’energia vera serve a verificare il
  modello (vedi il glossario). Risparmio ed errore del modello sono segnati
  “(approssimato)” quando ci sono lacune. Le date sono `AAAA-MM-GG` in ora locale (`-to`
  include tutto quel giorno) o istanti RFC 3339 (`-to` escluso); `-json` stampa il
  risultato completo.
- `run` legge la presa ogni `plug.poll_seconds`. Ogni 5 minuti e dopo le modifiche
  via API aggiorna sia la stima corrente sia il rapporto sugli ultimi 7 giorni.
  Al cambio di stato della presa, all’inizio e alla fine del riscaldamento e
  quando le letture diventano vecchie o riprendono, aggiorna la stima corrente.
  Salva insieme ogni decisione valida e lo stato del serbatoio. Senza rinnovo,
  il riscaldamento simulato dura al massimo 5 minuti e si interrompe all’ultima
  lettura prima di una lacuna. Durante la prova reale il servizio aggiorna la
  decisione anche a ogni lettura della presa. Si ferma con Ctrl-C o SIGTERM.

### Con launchd

C’è un esempio in `packaging/local.acquacalda.plist.example`: sostituisci `USERNAME`
(l’eseguibile è `~/bin/acquacalda`, vedi Compilazione), copialo in
`~/Library/LaunchAgents/` come `local.acquacalda.plist` e caricalo:

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.acquacalda.plist
```

I messaggi del servizio finiscono in `~/Library/Logs/acquacalda.log`. Per fermarlo e
scaricarlo:

```sh
launchctl bootout gui/$(id -u)/local.acquacalda
```

### Prova di 15 giorni

**La prova può accendere e spegnere la presa reale anche ad app chiusa.**
La configurazione di base resta `dry-run`. Il servizio rifiuta la modalità
permanente `live` nel file di configurazione. Prima di iniziare verifica
che l’impianto possa essere alimentato automaticamente e che i quattro
timer di accensione giornalieri corrispondano alla configurazione.
Il servizio controlla le regole memorizzate, l’ora e lo scarto di fuso
della presa. Non modifica i timer e non può garantirne l’esecuzione.

Per autorizzare la prova usa il binario aggiornato sul Mac del servizio.
Il comando registra una sola autorizzazione nel database locale. Riavvia
quindi il servizio aggiornato. Con l’agente già installato i comandi sono

```sh
~/bin/acquacalda trial-start -confirm-15-days
launchctl kickstart -k "gui/$(id -u)/local.acquacalda"
```

- **In attesa**. Il servizio mantiene la presa in sola lettura. Cerca due
  campioni in riscaldamento seguiti da due a riposo, a presa accesa e
  senza interruzioni. Verifica lo stacco riconosciuto dal modello e rilegge
  i timer. Se manca uno stacco valido entro 24 ore, la richiesta scade.
- **Prova live**. La prova dura 360 ore dall’avvio effettivo. Il menu mostra
  la scadenza. Riavvii e sospensioni non la spostano. La temperatura rimane una
  stima. Il modello usa la potenza misurata e le dispersioni. A presa spenta
  può ignorare un prelievo. Usa **Ho fatto una doccia** per segnalarlo.
  Anche il calendario e le prenotazioni possono cambiare le accensioni.
- **Comandi esterni**. Un’accensione osservata vicino all’orario di un
  timer segue il programma. Altrimenti vale come richiesta manuale.
  Uno spegnimento esterno rilevato interrompe la prova. I timer della
  presa rimangono indipendenti e possono riaccenderla.
- **Sospesa**. Con letture scadute o interrotte, il servizio sospende
  le decisioni automatiche fino a un nuovo stacco verificato. Prima di
  uno spegnimento ricontrolla i timer. Dopo ogni comando rilegge il relè.
  Se l’esito rimane incerto, interrompe il controllo e verifica il ripristino.
- **Termina…**. Usa questo pulsante anche prima di fermare il servizio.
  Alla scadenza o su richiesta il servizio controlla il relè e riaccende
  la presa se l’aveva spenta. Controlla l’esito nel menu. Se il Mac si
  ferma o perde la connessione, la presa può restare spenta fino a un
  timer, alla ripresa del servizio o a un intervento manuale. Chiudere
  l’app non termina la prova.

Il rapporto storico e i risparmi restano simulazioni. Durante la prova
i consumi effettivi si leggono dai valori reali della presa.

### API

Solo su loopback, all’indirizzo `listen` della configurazione. Risposte ed errori sono in
JSON (`{"error": "..."}`). Il servizio rifiuta le richieste con un `Host` che non sia di
loopback, quelle che arrivano da pagine web (intestazione `Origin`, o `Sec-Fetch-Site`
diversa da `none` e `same-origin`) e i corpi oltre 1 MiB.

Tutte le richieste richiedono una sola intestazione `Authorization: Bearer <token>`.
Senza credenziali valide l’API risponde con HTTP 401. Al primo avvio `run` genera
32 byte casuali e li scrive come 64 cifre esadecimali minuscole seguite da un
ritorno a capo nel file `api-auth/token` accanto alla configurazione. Il token è
indipendente dalla chiave Meross. Il servizio lo rilegge all’avvio e l’app prima
di ogni richiesta. L’app cerca il file nella posizione predefinita.

```text
~/Library/Application Support/acquacalda/api-auth/token
```

La cartella `api-auth` deve avere permessi `0700` e il file `0600`. Entrambi
devono appartenere all’utente che esegue il servizio e l’app. Se il token
esistente ha formato o permessi errati, il servizio si ferma senza sovrascriverlo.
Per sostituire una credenziale esposta, ferma il servizio, elimina soltanto
`api-auth/token` e riavvia il servizio. Non inviare il token nei parametri
dell’URL e non inserirlo nei log o nel repository.

Il token identifica chi può leggere quel file. Altri processi dello stesso
utente possono usarlo. HTTP locale con token non verifica l’identità del processo
in ascolto sulla porta. Mantieni l’API su loopback.

| Metodo | Percorso | Contenuto |
|---|---|---|
| GET | `/v1/status` | modalità, ultimo campione della presa, decisione corrente in `evaluation.decision` (temperatura stimata, docce stimate e richieste, motivo, `stale`, `uncertain` e, se presente, `uncertainty`), impostazione `at_home` con `on` e l’eventuale data `through`, eventuale prenotazione in `extra`, kWh ed euro di oggi |
| GET | `/v1/cycles?from&to` | cicli con inizio, fine, durata, kWh, euro, pausa prima, prelievo stimato |
| GET | `/v1/series?from&to&step` | per ogni passo (`step` come `5m` o `1h`): potenza media, temperatura esterna, nuvole, pioggia, temperatura e presa del serbatoio ombra, soglia richiesta (`required_c`), docce richieste (`need`) e motivo (`need_reason`) |
| GET | `/v1/daily?from&to` | `days` con una riga per giorno locale (`day`, mezzanotte RFC 3339), `real_kwh`, `real_eur`, `shadow_kwh`, `shadow_eur`, `baseline_kwh`, `saved_kwh`, `saved_eur`. Valori assenti a `null`. Il campo `approximate` segnala lacune nella simulazione. Condivide il limite di un calcolo alla volta con `report` |
| GET | `/v1/report?from&to` | ricostruzione storica del dry run, senza parametri l’ultimo rapporto calcolato, un solo calcolo alla volta (503 se ce n’è già uno) |
| PUT | `/v1/calendar` | `{"from","to","events":[{"title","start","end"}]}`: sostituisce gli eventi salvati nel periodo (al massimo 31 giorni) |
| PUT | `/v1/settings/at-home` | `{"on":true,"through":"2030-01-15"}` fino alla data inclusa, `{"on":true}` senza scadenza o `{"on":false}` per disattivare |
| GET | `/v1/forecast` | previsione delle prossime 24 ore sul programma confermato, senza scritture |
| PUT | `/v1/completed-showers` | registra una doccia appena fatta con `meter_cutoff`, `previous_liters` e `liters` (40, 65 o 85). Restituisce il nuovo totale `reported_liters` |
| GET | `/v1/showers` | fasce ordinarie di oggi e domani in `windows` e modifiche attive in `changes` |
| POST | `/v1/shower-changes/preview` | anteprima di un annullamento o spostamento senza scritture |
| PUT | `/v1/shower-changes` | conferma con lo stesso corpo dell’anteprima o ripristina con `{"action":"restore","id":7}` usando l’identificativo della modifica |
| POST | `/v1/extra-showers/preview` | anteprima senza scritture. Corpo con `count` (1 o 2) e `at` facoltativo, istante RFC 3339 entro le prossime 24 ore. Se omesso vale adesso |
| PUT | `/v1/extra-showers` | stesso corpo dell’anteprima per confermare o sostituire. Con `{"count":0}` annulla anche se manca una decisione aggiornata |
| POST | `/v1/trial/stop` | richiede la fine della prova. La risposta `{"stopping":true}` conferma la richiesta. Verificare poi lo stato del relè |
| POST | `/v1/heat-now` | accensione a mano per `manual_override_minutes` (in dry run vale per il serbatoio ombra) |

Durante la prova `GET /v1/status` include `trial.phase` (`waiting`, `active`,
`returning`, `finished`), l’eventuale `note` e, dopo l’avvio, `started` ed
`end`. La modalità è `live` nelle fasi `active` e `returning`. Verifica anche
`plug.on` e `plug.power_w`. La decisione rappresenta la richiesta del
programma e può differire dallo stato del relè. L’API non avvia prove.

Per segnalare una doccia usa i valori di `evaluation.decision` in
`GET /v1/status`. Copia l’ultimo stacco fisico `meter_cutoff` (RFC 3339)
e passa `reported_liters` come `previous_liters`, con zero se assente.
Se lo stacco o il totale sono cambiati, anche per un invio ripetuto,
il servizio risponde con 409. Rileggi lo stato e verifica il totale prima
di aggiungere un’altra doccia. Senza una stima e letture aggiornate il
servizio risponde con 422.

Per **A casa** il campo facoltativo `through` è una data locale nel formato
`AAAA-MM-GG`, da oggi in poi, ammessa solo con `on` attivo. La risposta conferma
la nuova impostazione, visibile anche in `GET /v1/status`. Ogni conferma
sostituisce la scadenza precedente. Il servizio conserva lo storico e usa la
nuova data anche per le previsioni.

La previsione contiene `from`, `to` e `current`. Ogni scenario riporta
`kwh`, `eur` e una serie `points` con `at`, `tank_c`, `showers`, `need`,
`need_reason`, `on`, `reason` ed `eur` cumulati. Il valore nullo di `showers`
indica disponibilità illimitata nel modello. I punti includono inizio e fine,
le decisioni ogni cinque minuti e i cambi delle prenotazioni. Con
`issue` uguale a `stale` o `uncertain` gli scenari sono assenti.

Aggiungi `?forecast=24h` ai POST di anteprima di `extra-showers` e
`shower-changes` per ricevere anche `forecast` con lo scenario `current` e
l’alternativa `proposed` quando la richiesta è fattibile e la stima attendibile.
La proposta extra sostituisce un’eventuale prenotazione solo nell’anteprima.

Per modificare una doccia, invia `start`, `end` e `remaining` della fascia scelta
con `"action":"cancel"` oppure `"action":"postpone"` e `to` in RFC 3339.
Il campo `remaining` conta le docce ordinarie ancora modificabili. Il campo
`total` include anche le richieste temporanee all’inizio della fascia o adesso
se la fascia è già iniziata. La risposta indica `before`, `after` e, per uno
spostamento, `target` all’orario di arrivo e `ready_at` se stimabile.
L’anteprima ha `id` zero. La conferma restituisce un `id` positivo e il
ripristino restituisce `restored` con lo stesso identificativo. Se la fascia
o la quantità è cambiata oppure la modifica è scaduta, aggiorna l’elenco
dopo HTTP 409. Lo spostamento usa gli stessi controlli di fattibilità delle
docce extra.

La risposta per le docce extra riporta `count`, `target`, `total` (riserva
effettiva all’inizio, incluse le modifiche), `created`, `start`,
`end`, `ready_at`, `heating_minutes` ed `extra_eur`. Se `issue` è presente,
`ready_at` è nullo e i campi di durata e costo vanno ignorati. I motivi
`stale`, `timeout` e `capacity` impediscono la conferma (HTTP 422). Il motivo
`uncertain` consente di salvare la richiesta. L’annullamento restituisce
`{"count":0}`.

Gli orari sono RFC 3339, per esempio `2026-12-19T07:00:00Z`. Nella query un fuso orario
con il `+` va scritto `%2B` (un `+` non codificato vale uno spazio), per esempio
`2026-12-19T08:00:00%2B01:00`. Se manca `to` vale adesso; se manca `from` vale 24 ore prima
di `to` (7 giorni per `report`). Un periodo dura al massimo 31 giorni.

La funzione seguente passa l’intestazione a `curl` sullo standard input. Il
token rimane fuori dagli argomenti del processo e dalla cronologia della shell.
**Gli ultimi due esempi modificano il programma e durante la prova possono comandare la presa.**

```sh
acquacalda_api() {
    local dir="$HOME/Library/Application Support/acquacalda"
    local address
    address=$(plutil -extract listen raw -o - "$dir/config.json") || return 1
    local endpoint="$1"
    shift
    sed 's/^/Authorization: Bearer /' "$dir/api-auth/token" |
        curl -q --noproxy '*' -fsS --header @- "$@" "http://$address/v1/$endpoint"
}

acquacalda_api status
acquacalda_api 'cycles?from=2026-12-18T07:00:00Z&to=2026-12-19T07:00:00Z'
acquacalda_api report -G --data-urlencode from=2026-12-18T00:00:00+01:00 --data-urlencode to=2026-12-19T00:00:00+01:00
acquacalda_api extra-showers/preview -X POST -H 'Content-Type: application/json' -d '{"count":1}'
acquacalda_api settings/at-home -X PUT -d '{"on": true}'
acquacalda_api heat-now -X POST
```

## Glossario

- **Vero e ombra**: “vero” è lo scaldabagno reale, che durante il dry run resta sempre
  acceso; “ombra” è un serbatoio simulato, acceso e spento dalle decisioni del servizio,
  che subisce gli stessi prelievi d’acqua stimati da quello vero.
- **Sempre acceso simulato**: lo stesso serbatoio simulato, con gli stessi prelievi e dallo
  stesso istante, ma con lo scaldabagno sempre acceso, che segue il proprio termostato:
  dopo ogni stacco riparte solo quando il serbatoio si è raffreddato della banda del
  termostato. È il termine di confronto del risparmio, e il risparmio è giusto quanto il
  sempre acceso simulato somiglia allo scaldabagno vero: con una banda o dispersioni
  sbagliate consuma più o meno del vero, e la differenza si vede nell’errore del modello.
- **Banda del termostato**: di quanti gradi il serbatoio si raffredda sotto lo stacco prima
  che il termostato dello scaldabagno riaccenda la resistenza (`tank.thermostat_band_k`).
  Il rapporto la confronta con quella stimata dai cicli di sole dispersioni: i cicli che
  seguono uno stacco senza prelievi né lacune, dove il calore rimesso, meno le dispersioni
  durante il riscaldamento, diviso per la capacità termica del serbatoio dà la banda. Se le
  due differiscono, conviene correggere la configurazione.
- **Errore del modello**: energia vera meno energia del sempre acceso simulato, a parità di
  serbatoio finale, in kWh e in percentuale del sempre acceso. Mostra quanto il modello
  (dispersioni, banda del termostato, prelievi stimati) si scosta dalla presa, ed è proprio
  la differenza fra il risparmio misurato sull’energia vera e quello misurato sul sempre
  acceso simulato: dice quanto fidarsi del risparmio. Un valore positivo vuol dire che lo
  scaldabagno vero ha consumato più del modello.
- **Prelievo stimato**: calore preso dal serbatoio, ricavato dall’energia di un ciclo di
  riscaldamento meno le dispersioni dall’ultimo stacco del termostato.
- **Lacuna**: periodo in cui i prelievi non si vedono uno per uno (dati mancanti, presa
  spenta). Se la lacuna si chiude con uno stacco, il suo prelievo totale è noto ed entra
  nell’ombra in un blocco solo all’inizio della lacuna; alla fine dei dati è sconosciuto.
- **Non simulato**: i dati prima del primo stacco del termostato, quando lo stato del
  serbatoio non si conosce ancora.
- **Frazione utile**: la quota del calore nel serbatoio che le docce riescono davvero a
  usare (il resto si perde nella miscelazione con l’acqua fredda che entra). Con la sola
  presa non si misura: per questo il rapporto mostra 0,7, il valore configurato e 1,0.
- **A parità di serbatoio finale**: alla fine del periodo i serbatoi hanno temperature
  diverse. All’energia ombra si aggiunge (o si toglie) il calore che porta l’ombra alla
  temperatura finale del sempre acceso simulato, e il risparmio usa questo valore. Allo
  stesso modo l’errore del modello porta il vero, stimato dall’ultimo stacco del
  termostato, alla temperatura finale del sempre acceso.
- **Doccia fredda**: un prelievo che nell’ombra trova meno calore utile di quello preso.
- **Minuti con meno docce del richiesto**: minuti in cui l’ombra ha meno docce pronte di
  quelle richieste; contano solo fuori dalle fasce di risparmio (quando ne serve almeno una).
- **Decisione vecchia** (`stale`): la presa non risponde da più di tre letture; l’ombra è
  lasciata raffreddare fino ad adesso e la decisione non viene salvata.
- **Riserva incerta** (`uncertain`) indica che le letture possono nascondere un
  prelievo. Il campo `uncertainty` vale `heating` durante un ciclo, `off` con presa
  spenta o `gap` dopo un’interruzione fino al prossimo stacco. Le docce stimate
  restano provvisorie. Anche a ciclo concluso, se mancano letture, il calore
  prelevato si può solo approssimare.
- **Motivi della decisione**: `manuale` (scalda adesso o accensione a mano), `carica
  settimanale`, `sotto il richiesto` (l’ombra è più fredda di quanto serve adesso o per
  preriscaldare), `isteresi` (continua a scaldare fino al margine), `pronto` (abbastanza
  caldo), `stima incerta` (riserva da confermare), `fascia di risparmio` (nessuna doccia richiesta adesso).
- **Motivi delle docce richieste**: `vacanza`, `notte`, `giorno` (fascia diurna),
  `allenamento` (fascia diurna allungata), `trasferta` (una persona via: una doccia),
  `base`, `docce extra` (richiesta temporanea), `riserva ridotta` (una o più
  docce tolte dalla fascia), `doccia posticipata` (riserva aggiunta per due ore).

## Privacy

Nomi, orari delle fasce, indirizzo della presa e identificativi dei sensori stanno solo
nel file di configurazione, fuori dal repository; `config.example.json` contiene solo
valori di esempio. La chiave della presa resta nel Portachiavi e non compare nei messaggi
di errore. Il database di Termometri e quello del vecchio registratore sono aperti in sola
lettura; la posizione salvata da Termometri non viene mai letta.
