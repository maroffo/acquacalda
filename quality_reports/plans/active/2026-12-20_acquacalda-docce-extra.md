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

## Decisions

| N. | Scelta | Motivo |
|---|---|---|
| 1 | Fissare il totale alla riserva ordinaria prevista all’ora scelta più le docce extra. Rispettare eventuali minimi ordinari più alti. | L’anteprima mostra il totale che si sta prenotando. |
| 2 | Una richiesta alla volta entro 24 ore. La conferma sostituisce la precedente in una transazione. | Si può correggere l’orario senza sommare richieste. |
| 3 | Conservare ora di creazione, inizio, fine ed eventuale annullamento. | Lo storico deve mostrare il preriscaldamento già avvenuto senza anticipare la conoscenza della richiesta. |
| 4 | Confrontare due simulazioni fino alla scadenza, con temperatura di ingresso costante e senza altri prelievi. | La differenza di spesa comprende anche il mantenimento della riserva. |
| 5 | Bloccare le richieste irrealizzabili o basate su letture vecchie. Con dati incerti consentire la richiesta senza promettere disponibilità. | La sola presa non permette di misurare il calore residuo. |

## Surprises & Discoveries

La ricerca del fabbisogno futuro si fermava al massimo ordinario. Il nuovo
calcolo considera a parte la scadenza di preriscaldamento. La richiesta può
iniziare e terminare tra due valutazioni periodiche, quindi il servizio si
risveglia anche a questi due istanti.

## Outcomes & Retrospective

Superati `make check`, `make test-e2e`, `make vuln`, compilazione Swift, 17 test
Swift e verifica della firma ad hoc. Il servizio aggiornato risponde in dry run.
Controllate le viste SwiftUI in una finestra di prova con anteprime autentiche
e una prenotazione sintetica. Le verifiche di conferma e annullamento usano
un database temporaneo e una presa simulata. Nessuna prenotazione di prova
salvata nel servizio in uso. La stima potrà cambiare dopo ulteriori prelievi.
