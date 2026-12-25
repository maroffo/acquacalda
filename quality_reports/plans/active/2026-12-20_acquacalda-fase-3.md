# ABOUTME: Phase 3 design and offline tests for a heater with relay feedback.
# ABOUTME: Records the limits of plug readings and the checks before any hardware trial.

# Acquacalda, preparazione della fase 3

Dopo le verifiche in simulazione, il proprietario ha autorizzato una sola prova
in produzione per 15 giorni, senza sonda. Restano invariati i timer, il file
di configurazione e le regole del fabbisogno. La prova inizia al primo stacco
verificato dopo la richiesta. Le sezioni sulla simulazione documentano il
lavoro precedente alla prova.

## Progress

- [x] Confrontare le decisioni correnti con una risposta prudenziale e una misura ideale.
- [x] Provare le fasce di risparmio, la riserva ordinaria, le prenotazioni e la carica completa.
- [x] Provare dati scaduti, arresto, timer indipendente e ripresa.
- [x] Documentare i risultati, i limiti e le prove da fare con una sonda.

- [x] Verificare orologio e timer con letture firmate, senza modifiche alla presa.
- [x] Implementare la prova a tempo, l’arresto dall’app e il ritorno al termostato.
- [x] Verificare su dati sintetici l’avvio, il comando con riscontro, l’arresto e la scadenza.
- [x] Aggiornare app e servizio, registrare la richiesta e verificare lo stato di attesa.
- [ ] Valutare i dati raccolti durante la prova e il ripristino finale effettivo.

## Decisions

| N. | Scelta per le prove | Motivo |
|---|---|---|
| 1 | Isolare tutto nei file Go di test. | Il servizio distribuito rimane in dry run. |
| 2 | Simulare un serbatoio separato dallo stato stimato. Ogni decisione cambia i campioni successivi. | Una traccia raccolta con la presa sempre accesa rivela prelievi invisibili quando manca alimentazione. |
| 3 | Confrontare gli stessi prelievi e correggere l’energia per il calore residuo. | Un serbatoio lasciato scarico può sembrare più economico. |
| 4 | Trattare un campione scaduto come motivo di sospensione. Nel simulatore si conserva l’ultimo stato del relè. | Una valutazione vecchia non deve annullare una riaccensione indipendente. |
| 5 | Provare una misura ideale e una misura con errore positivo. | Quantificare l’effetto di una sonda che sovrastima la temperatura media. |
| 6 | Distinguere il limite di due ore di «Scalda adesso» da una richiesta di piena carica. | Una scadenza da sola non dimostra lo stacco del termostato. |
| 7 | Abilitare il controllo solo con conferma esplicita da riga di comando e stato persistente monouso. | L’API può terminare la prova. Un riavvio non può farla ripartire o estenderla. |
| 8 | Attendere al massimo 24 ore due letture in riscaldamento e due a riposo consecutive con relè acceso. Ricontrollare i quattro timer all’avvio effettivo e prima di spegnere. | Evitare di basare il primo comando su una vecchia decisione ombra. |
| 9 | Nelle 360 ore usare il calore osservato e le segnalazioni di docce. Allo stacco ripartire dalla temperatura configurata. | Il calore comandato può differire da quello fornito. |
| 10 | Registrare l’intenzione prima del comando, rileggere il relè dopo, interrompere per spegnimento esterno o esito incerto. | Evitare tentativi alla cieca e rispettare lo spegnimento manuale osservato. |
| 11 | A fine prova rimettere sotto tensione solo una presa spenta dal servizio. | Se il processo non è in esecuzione restano i timer indipendenti. |

## Proposta per la fase 3

Le scelte seguenti descrivono il progetto da verificare. Nessuna introduce un
percorso di comando nel servizio.

1. **Misura**. Conservare separatamente il campione della presa, la temperatura
   osservata con il suo orario, la stima del serbatoio ombra e l’ultimo stacco
   attendibile. Distinguere sempre una lettura assente da una lettura a zero.
   La presa può essere alimentata senza che la resistenza consumi.
2. **Riserva**. Continuare a calcolare il fabbisogno con `schedule.Planned` e
   `policy.Decide`. Usare due docce come base nei casi di prova. Conservare
   fasce di risparmio, calendario, modifiche per quantità, isteresi, margine
   di preriscaldamento e carica settimanale. Una prenotazione cambia il
   fabbisogno. Solo un prelievo cambia il calore disponibile.
3. **Consenso e affidabilità**. Tenere separati il calcolo della decisione
   e la facoltà di applicarla. Senza consenso esplicito, restare in dry run.
   Con misura mancante, scaduta, incompatibile o con esito precedente ignoto,
   sospendere il controllo automatico e segnalare la condizione. Non riusare
   decisioni precedenti al guasto. Verificare anche la provenienza delle
   accensioni esterne, che possono essere manuali o dovute ai timer.
4. **Ritorno al termostato**. Un eventuale passaggio volontario al controllo
   tradizionale richiederebbe una verifica indipendente dello stato finale.
   Un arresto improvviso non può eseguire quell’operazione. Per ogni timer
   andrebbero verificati esistenza, autonomia dal servizio e tempo massimo
   senza alimentazione. Il file di configurazione non ne dimostra l’efficacia.
   Dopo il riavvio controllare il primo campione e la continuità dei dati
   prima di riprendere. Un campione recente non chiude una lacuna passata.
5. **Carica completa su richiesta**. Come ipotesi separata dal comando attuale,
   prevedere annullamento, scadenza e stato esplicito di carica non confermata.
   Per la prova si osserva il primo ciclo nell’intervallo. Lo stacco deve
   avvenire con il relè alimentato e senza una lacuna nelle letture. Un
   successivo ciclo indipendente non convalida la richiesta scaduta.
   La durata massima e la funzione richiedono una decisione del proprietario.

## Riproduzione

Dalla radice del progetto basta eseguire

```sh
go test -count=1 -v ./internal/engine -run '^TestPhase3'
```

I test usano campioni generati in memoria e un archivio temporaneo. La prova
con ritorno delle letture parte da uno stacco osservato. Per sei ore la presa
virtuale alimenta o esclude una resistenza con termostato. Si campiona ogni
30 secondi e si rivaluta ogni cinque minuti e alle transizioni osservabili.
Una decisione entra in vigore al campione successivo. Il simulatore conosce
i prelievi, mentre `Current` riceve soltanto le letture disponibili fino a quel
momento. Il confronto con la sonda ideale usa direttamente la temperatura media
del serbatoio simulato come ingresso di `policy.Decide`.

I quattro casi usano il medesimo serbatoio sintetico di `liveTrace`, frazione
utile 0,85, ingresso a 10 °C e riserva costante di due docce. Sono prove di
sensibilità. La temperatura reale allo stacco e la risposta della futura
sonda rimangono da misurare.

## Surprises & Discoveries

La presa risponde con un indice e richiede una lettura separata per ogni
regola. Un solo campione a potenza nulla non distingue una pausa della
resistenza dalla mancanza di alimentazione. La prova verifica anche lo stato
del relè. Un prelievo con relè spento resta invisibile se non segnalato.

Un arresto del processo lascia il relè nello stato precedente. Se era spento
e manca un timer indipendente, il termostato resta senza alimentazione per
tutta l’interruzione. Il ritorno al controllo del termostato previsto nella
decisione 5 della fase 1 dipende dall’intervento successivo di un timer.

## Outcomes & Retrospective

### Riserva dopo il prelievo

Nella prova da 3,2 kWh il prelievo avviene un’ora dopo l’inizio. Il deficit
conta il tempo con meno di due docce disponibili nel serbatoio di prova.
Il prelievo iniziale è soddisfatto in tutti e quattro i casi.

| Strategia simulata | Tempo sotto riserva | Docce finali | Energia elettrica | Energia a parità di carica finale |
|---|---:|---:|---:|---:|
| Seguire la decisione ombra anche se incerta | 5 ore, ancora in deficit alla fine | 1,62 | 0 Wh | 3.410 Wh |
| Alimentare a ogni incertezza | 40 min | 2,93 | 3.383 Wh | 3.519 Wh |
| Misura ideale della temperatura media | 40 min e 30 s | 2,06 | 1.137 Wh | 3.456 Wh |
| Solo termostato sempre alimentato | 40 min | 2,93 | 3.383 Wh | 3.519 Wh |

L’ultima colonna somma al consumo il calore mancante rispetto alla carica
iniziale. L’energia usata per mantenere la riserva può essere rinviata oltre
la fine della prova. Questi risultati non stimano il risparmio della casa.

- Con la sola decisione ombra, i campioni con e senza prelievo sono identici.
  La stima resta incerta e il relè virtuale resta spento. In una seconda prova,
  un ulteriore prelievo da 3,7 kWh un’ora dopo il primo supera il calore utile
  disponibile in questo caso. Con misura ideale entrambi vengono soddisfatti.
- Per i tre prelievi provati (zero, 0,6 e 3,2 kWh), alimentare a ogni incertezza
  consuma quanto lasciare il termostato sempre alimentato. La presa virtuale
  appena spenta genera essa stessa incertezza.
- Con una misura simulata superiore di 5 °C alla temperatura media, la riserva
  finale scende a 1,90 docce e il deficit dura tutte le cinque ore successive.
  Questo errore è un’ipotesi di prova, indipendente dalle caratteristiche della
  futura sonda.
- In una prova separata con il processo fermo, il timer sintetico interviene
  73 minuti dopo il prelievo e il deficit dura 115 minuti complessivi. Senza
  timer il deficit prosegue fino al termine. Con il processo attivo e campioni
  mancanti le decisioni scadute non cambiano lo stato del relè virtuale.
  Alla ripresa, la prima lettura è recente ma la riserva è ancora incerta.

### Programma e carica completa

La previsione senza prelievi verifica il preriscaldamento prima del rientro
da un’assenza, una prenotazione extra durante l’assenza e il passaggio da
una a tre docce dopo un posticipo, con ritorno a due alla scadenza.
Partendo da 53 °C il comando manuale scade dopo due ore a 78,8 °C. La
carica settimanale arriva allo stacco simulato. Nella prova separata di
alimentazione continua dalla stessa temperatura iniziale il primo stacco
arriva dopo 2 ore e 53 minuti. La prova rifiuta una fine ciclo interrotta,
una lacuna allo stacco e una scadenza precedente allo stacco.

### Prossime verifiche con una sonda

- Raccogliere in sola lettura temperatura, istante e qualità della misura,
  affiancandoli alle decisioni correnti. Verificare che cosa misura il sensore
  rispetto alla temperatura media, inclusi ritardo, stratificazione e deriva.
- Confrontare più cicli e prelievi ravvicinati. Misurare il massimo errore per
  eccesso sulla riserva e il tempo di rilevamento, separando i dati usati per
  la calibrazione da quelli usati per la verifica.
- Ripetere le prove con errori e ritardi misurati, perdita di comunicazione,
  riavvio a ciclo aperto e timer mancanti. Verificare le condizioni di ripresa
  e distinguere il tempo sotto riserva dai prelievi effettivamente insoddisfatti.
- Concordare con il proprietario obiettivi e limiti accettabili prima di
  modificare la politica. La simulazione non certifica temperatura reale,
  protezioni dell’impianto o affidabilità dei timer. Qualunque prova di comando
  fisico resta esclusa senza un’autorizzazione separata.

### Verifica della modifica

Superati i test della fase 3, i test di sola lettura del servizio,
`make check`, `make test-e2e` e `make vuln`. La modifica contiene solo test
Go e documentazione. Nessuna installazione o modifica al servizio attivo.

### Prova in produzione

Verificati il controllo dell’orologio e delle regole di accensione sulla
presa in sola lettura. Il servizio aggiornato ha registrato la richiesta
e l’API ha confermato la fase di attesa. Il timer della prova parte allo
stacco verificato. L’app mostra fase, scadenza e stato del relè.

Superati `make check`, `make test-e2e`, `make vuln`, compilazione Swift, 26 test
Swift e verifica della firma. Controllato il menu in entrambe le modalità di
aspetto con dati sintetici. Il percorso di comando e il ripristino alla
scadenza sono stati provati con un relè simulato. L’esito dei 15 giorni
richiede le osservazioni sul campo.
