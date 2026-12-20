# ABOUTME: Plan for a 24-hour dry-run forecast and shower edit comparisons.
# ABOUTME: Records the simulation assumptions, scope and verification of the forecast.

# Acquacalda, prossime 24 ore

Il proprietario ha autorizzato una previsione autenticata in sola lettura
con confronto delle modifiche alle docce. Restano invariate le regole del
servizio e la presa rimane in sola lettura.

## Progress

- [x] Verificare che entrambe le simulazioni partano dalla stessa stima.
- [x] Esporre programma e confronto senza scritture.
- [x] Integrare grafici, tabella e anteprime nell’app.
- [x] Verificare servizio e app e documentare le ipotesi.

## Decisions

| N. | Scelta | Motivo |
|---|---|---|
| 1 | Proiettare 24 ore effettive a partire dalla stima corrente. Temperatura d’ingresso costante e nessun nuovo prelievo. | Usare le stesse ipotesi delle anteprime. La riserva richiesta non equivale a un consumo certo. |
| 2 | Riutilizzare la simulazione delle docce extra, con le decisioni periodiche e i confini delle prenotazioni. | Mantenere la stessa fisica, la stessa politica e la stessa tariffa. |
| 3 | Con una stima vecchia o incerta, mostrare il motivo e sospendere la proiezione. | Evitare di promettere una disponibilità o un costo senza dati attendibili. |
| 4 | Usare una finestra separata con confronto fisso e programma aggiornato ogni cinque minuti. | La modifica rimane in anteprima finché il proprietario non la conferma dal menu. |
| 5 | Richiedere il confronto tramite `?forecast=24h` nelle due anteprime esistenti. | Mantenere invariati gli altri client, la validazione delle richieste e le operazioni di conferma. |

## Surprises & Discoveries

Con una modifica tra due valutazioni, la simulazione breve spostava anche
i controlli successivi. Nella previsione giornaliera i controlli periodici
restano allineati tra i due scenari, con una decisione aggiuntiva al cambio
di fascia della prenotazione. Un test copre questo caso. La tabella alla
larghezza minima tagliava il costo, ora le colonne numeriche hanno larghezze
dedicate.

## Outcomes & Retrospective

Superati `make check`, `make test-e2e`, `make vuln`, compilazione Swift, 23 test
Swift e verifica della firma ad hoc. Il servizio aggiornato risponde in dry run.
Verificate localmente la previsione e le tre anteprime senza modificare
l’agenda. Avviato il bundle locale e controllate le viste SwiftUI in una
finestra privata di prova in modalità chiara e scura, inclusa la tabella
alla larghezza minima. La previsione descrive il mantenimento della riserva.
Rimane da misurare la differenza rispetto ai consumi con prelievi reali.
