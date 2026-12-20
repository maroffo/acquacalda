# ABOUTME: Temporary shower reservations in the authenticated dry-run service and app.
# ABOUTME: Tracks approval, decision semantics, preview assumptions and verification.

# Acquacalda, docce extra

La PR #4 è confluita in `main`. Il proprietario ha autorizzato una o due docce
extra per due ore dall’istante scelto, subito o su prenotazione, anche nelle
fasce di risparmio. Rimane escluso il controllo della presa.

## Progress

- [x] Verificare che la prenotazione alzi la riserva e consenta il preriscaldamento.
- [x] Salvare e annullare la richiesta conservando lo storico.
- [x] Stimare disponibilità e costo, distinguendo ritardo, incertezza e capacità insufficiente.
- [x] Collegare le richieste autenticate e aggiornare lo stato a inizio e fine intervallo.
- [x] Integrare anteprima, gestione e annullamento nel menu macOS.
- [x] Verificare servizio, app e istruzioni nel README.

Dopo il merge della PR #5 il proprietario ha autorizzato anche modifiche
alle docce programmate, per quantità e senza nomi, sempre in dry run.

- [x] Integrare riduzione e spostamento nella simulazione con ripristino e scadenza.
- [x] Verificare anteprima, conferma, conflitti, autenticazione e riavvio del servizio.
- [x] Provare il client Swift con risposte sintetiche.
- [x] Verificare le viste del menu e documentare il flusso.

## Decisions

| N. | Scelta | Motivo |
|---|---|---|
| 1 | Fissare il totale alla riserva ordinaria prevista all’ora scelta più le docce extra. Rispettare eventuali minimi ordinari più alti. | L’anteprima mostra il totale che si sta prenotando. |
| 2 | Una richiesta alla volta entro 24 ore. La conferma sostituisce la precedente in una transazione. | Si può correggere l’orario senza sommare richieste. |
| 3 | Conservare ora di creazione, inizio, fine ed eventuale annullamento. | Lo storico deve mostrare il preriscaldamento già avvenuto senza anticipare la conoscenza della richiesta. |
| 4 | Confrontare due simulazioni fino alla scadenza, con temperatura di ingresso costante e senza altri prelievi. | La differenza di spesa comprende anche il mantenimento della riserva. |
| 5 | Bloccare le richieste irrealizzabili o basate su letture vecchie. Con dati incerti consentire la richiesta senza promettere disponibilità. | La sola presa non permette di misurare il calore residuo. |
| 6 | Ridurre di una doccia la sola riserva ordinaria della fascia. Posticipare aggiunge una doccia per due ore alla destinazione. | Il proprietario vuole modificare quantità senza identificare persone o cambiare il calendario. |
| 7 | Proporre le fasce di oggi e domani, con un taglio a mezzogiorno e a mezzanotte locali. Dopo la fine della fascia si può scegliere un inizio entro 48 ore da ora. | Separare mattina e sera anche nei giorni con riserva continua e permettere di passare al giorno successivo. |
| 8 | Salvare le due parti con un unico identificativo. Ricontrollare intervallo, quantità residua e fattibilità prima di scrivere. | Evitare duplicazioni e modifiche parziali. Il ripristino conserva lo storico. |

## Surprises & Discoveries

La ricerca del fabbisogno futuro si fermava al massimo ordinario. Il nuovo
calcolo considera a parte la scadenza di preriscaldamento. La richiesta può
iniziare e terminare tra due valutazioni periodiche, quindi il servizio si
risveglia anche a questi due istanti.

Il test con presa simulata ha evidenziato che «A casa» può cambiare anche
fra due minuti interi. Per le fasce e la verifica della capacità si considerano
anche gli istanti esatti dei cambi di stato e degli eventi.

Il controllo della capacità per le due ore poteva bloccare anche una doccia
extra indipendente, se il fabbisogno ordinario aumentava dopo il suo inizio.
Un test di regressione verifica che il controllo esteso intervenga solo
quando una modifica si sovrappone alla prenotazione.

## Outcomes & Retrospective

Superati `make check`, `make test-e2e`, `make vuln`, compilazione Swift, 17 test
Swift e verifica della firma ad hoc. Il servizio aggiornato risponde in dry run.
Controllate le viste SwiftUI in una finestra di prova con anteprime autentiche
e una prenotazione sintetica. Le verifiche di conferma e annullamento usano
un database temporaneo e una presa simulata. Nessuna prenotazione di prova
salvata nel servizio in uso. La stima potrà cambiare dopo ulteriori prelievi.

Per la gestione delle docce programmate sono passati di nuovo i controlli Go
e i 20 test Swift. Verificati compilazione, firma e avvio del bundle locale.
Controllate le viste SwiftUI del menu, incluse le anteprime di annullamento
e spostamento e il ripristino con dati sintetici, in una finestra di prova.
Dopo il riavvio del servizio, entrambe le anteprime autenticate hanno ridotto
di uno la riserva all’origine senza salvare modifiche. I test su database
temporaneo coprono anche conferme concorrenti, destinazioni in fascia di
risparmio, scadenze e ripristino. La presa simulata ha ricevuto solo letture.
