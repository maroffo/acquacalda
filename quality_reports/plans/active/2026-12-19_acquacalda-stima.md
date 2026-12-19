# ABOUTME: Phase 3 preparation for comparing online decisions with retrospective replay.
# ABOUTME: Synthetic tests, persisted dry-run estimates and uncertainty in the menu bar.

# Acquacalda, verifica della stima prima della fase 3

**Stato** Le fasi 1 e 2 sono confluite in `main` con le PR #1 e #2. Il servizio
resta in dry run. Dopo le prove sintetiche, il proprietario ha autorizzato la
separazione fra stima corrente e rapporto storico e la gestione dell’incertezza.
La PR #3 è confluita in `main`. Il proprietario ha poi autorizzato il token
condiviso su HTTP locale previsto dalla decisione 28 della fase 1.
Il comando reale della presa rimane escluso.

## Domanda

Quante docce resterebbero se il serbatoio seguisse esclusivamente le decisioni
disponibili al momento di ogni lettura? Il rapporto ricostruisce i prelievi a
partire dagli stacchi del termostato. Quando incorpora uno stacco, ricalcola
anche le decisioni successive all’inizio del prelievo. Alcune di quelle decisioni
possono quindi comparire nel rapporto senza essere mai state emesse in tempo reale.

## Riproduzione

Dalla radice del progetto eseguire il comando seguente.

```sh
go test ./internal/engine -run '^Test(Live|Current)' -count=1 -v
```

Le prove usano soltanto dati sintetici. Le prove `TestCurrent` verificano lo
stato persistente. Le prove `TestLive` descritte qui sotto mantengono il metodo
precedente come riferimento per il confronto. Il meteo è costante, il calendario è
vuoto e la riserva richiesta è di due docce, salvo nella prova di cambio fascia.
La simulazione dura sei ore e il prelievo avviene dopo un’ora. Si confrontano
tre calcoli.

1. Il rapporto usa l’intera serie e colloca il prelievo stimato prima del riavvio
   della resistenza, secondo il modello della fase 1.
2. La valutazione progressiva usa solo i campioni disponibili fino a ciascun
   istante. Per dare al rilevatore l’opportunità di vedere ogni variazione si
   ricalcola a ogni campione, ogni 30 secondi. Il servizio normalmente rivaluta
   ogni cinque minuti. Si confrontano anche le decisioni ottenute eliminando
   fisicamente i campioni futuri dalla serie in memoria.
3. Due serbatoi di prova subiscono il prelievo sintetico noto e tengono memoria
   del calore realmente applicato nella prova. Il primo segue le decisioni
   progressive. Il secondo scalda anche quando una lettura indica che è in corso
   un ciclo ancora senza stacco. L’energia viene confrontata a parità di calore finale.

## Risultati sui dati sintetici

Nei primi 20 minuti dopo prelievi da 0,6 e 3,2 kWh la serie delle letture della
presa è identica. Una regola che segnalasse un deficit dopo 15 minuti di ciclo
aperto produrrebbe un falso allarme nel primo caso. La regola della fase 2, basata
sulle docce disponibili al momento, perde invece il deficit del secondo caso
con frazione utile 0,85.

| Frazione utile | Minuti di deficit ricostruiti per 3,2 kWh | Minuti visibili nelle decisioni progressive |
|---|---:|---:|
| 0,70 | 91 | 0 |
| 0,85 | 37 | 0 |
| 1,00 | 1 | 0 |

Con frazione utile 0,85 il prelievo da 3,2 kWh è soddisfatto. Il problema è
la riserva dopo l’uso. A fine prova il rapporto stima 2,05 docce, mentre il
serbatoio che segue le sole decisioni progressive ne conserva 1,63.

| Prelievo | Deficit con decisioni progressive | Deficit scaldando anche a ciclo aperto | Energia aggiuntiva a parità di calore finale |
|---|---:|---:|---:|
| Nessuno | 0 min | 0 min | 2,3 Wh |
| 0,6 kWh | 0 min | 0 min | 27,9 Wh |
| 3,2 kWh | 299 min, ancora in corso alla fine della prova | 39 min | 107,4 Wh |

Le due alternative ricevono la stessa traccia di potenza di un apparecchio
sempre alimentato. È un esperimento sul ritardo di osservazione. Con la presa
spenta, un prelievo può essere invisibile e la traccia cambierebbe. I valori
della tabella non quantificano il risparmio o il comfort dell’impianto reale.

### Prova con ritorno delle letture

In una prova separata, una presa interamente finta alimenta il serbatoio di
test secondo la decisione precedente. Dopo il primo stacco si confrontano
due casi, uno senza prelievo e uno con 3,2 kWh prelevati. Le letture rimangono
identiche finché la presa finta resta spenta. Dopo 20 minuti dal prelievo la
stima è di 2,96 docce in entrambi i casi. Il serbatoio di prova ne contiene
2,96 nel primo caso e 1,68 nel secondo.

Un singolo intervallo alimentato nel simulatore distingue i due casi tramite
la potenza. Questo segnala la richiesta di calore del termostato senza dire
quanto sia grande il prelievo. Non è stato eseguito alcun comando fisico.

## Progress

- [x] Confronto tra la serie troncata, lo stacco e il recupero ricostruito.
- [x] Verifica delle tre frazioni utili, delle sole dispersioni e di due prelievi ravvicinati.
- [x] Verifica del cambio di fascia, di un ritardo nelle letture e di un ciclo interrotto.
- [x] Confronto energetico su traccia fissa delle due risposte al ciclo aperto.
- [x] Prova con una presa finta in cui il comando modifica le letture successive.
- [x] Autorizzazione del proprietario alla modifica della stima in dry run.
- [x] Salvataggio atomico dello stato della simulazione e della decisione.
- [x] Verifica del prelievo conteggiato una sola volta e del recupero successivo.
- [x] Separazione dello stato corrente dal rapporto nell’API e nel servizio.
- [x] Indicatore di incertezza e verifica degli avvisi con orologio sintetico.
- [x] Avvio del bundle, verifica delle viste e ripresa del servizio dopo il riavvio.
- [x] Prove sulla scadenza fra due secondi e sulla ripresa dopo letture scadute.
- [x] Credenziale privata per tutti gli endpoint e lettura dal client macOS.
- [x] Verifica locale di rifiuto senza credenziali, accesso autenticato e permessi.

## Decisions

| N. | Decisione | Motivo |
|---|---|---|
| 1 | Conservare la ricostruzione per grafici, costi e rapporto. Usare lo stato corrente per la barra e gli avvisi. | Lo storico può attribuire calore a decisioni mai prese. |
| 2 | Partire dall’ultimo stacco osservato nei sette giorni precedenti se manca uno stato recente. Salvare la decisione e lo stato nella stessa transazione. | Le decisioni delle versioni precedenti derivano dal rapporto. Un riavvio deve conservare il nuovo stato. |
| 3 | Sottrarre il calore stimato una sola volta allo stacco che rivela il prelievo. Limitare il riscaldamento simulato al periodo della decisione e all’ultima lettura prima di una lacuna. | Si può ricostruire il prelievo senza inventare un recupero retroattivo. |
| 4 | Aggiornare la decisione anche ai cambiamenti della presa e della validità dei campioni. | Il rapporto richiede più lavoro e può attendere il prossimo aggiornamento periodico. |
| 5 | Dare precedenza alla decisione vecchia, poi alla riserva incerta, poi al deficit. Richiedere 15 minuti consecutivi di deficit attendibile. | Una lettura sconosciuta interrompe il conteggio senza riarmare un avviso già inviato. |
| 6 | Verificare la scadenza all’istante della lettura e conservare lo stato termico al secondo. | Anche un ritardo inferiore a un secondo può superare la soglia dei tre intervalli. |
| 7 | Usare un token casuale in `api-auth/token` accanto alla configurazione. Il servizio lo crea e l’app lo rilegge prima di ogni richiesta. | Il proprietario ha scelto HTTP locale. Le credenziali restano separate dalla chiave della presa. |
| 8 | Richiedere il token anche per le letture e mantenere i controlli HTTP precedenti. | Tutti gli endpoint devono rifiutare richieste prive di credenziali valide. |

## Surprises & Discoveries

- Prima dello stacco, prelievi di entità diversa possono produrre le stesse letture.
  Con la presa spenta un prelievo può rimanere del tutto invisibile.
- Al primo avvio il nuovo punto di partenza può cambiare la temperatura in barra.
  In seguito uno stacco fisico conferma il prelievo senza riportare il serbatoio
  simulato alla temperatura di piena carica.
- Se la prima lettura fallisce, un campione salvato può essere ancora valido.
  Il servizio ne controlla la scadenza anche prima della prima lettura riuscita.
- Con intervalli di lettura brevi, una serie può diventare vecchia prima che
  la distanza fra i campioni superi il limite delle lacune. Alla ripresa occorre
  evitare di attribuire calore al periodo già dichiarato scaduto.

## Outcomes & Retrospective

Nella prova sintetica con prelievo di 3,2 kWh lo stato corrente indica incertezza
durante il ciclo. Allo stacco rileva meno di due docce, mentre la ricostruzione
storica ha già recuperato la riserva. Solo il riscaldamento simulato successivo
permette alla stima corrente di recuperare. I costi storici restano una simulazione
retrospettiva e non misurano il rendimento di questa nuova sequenza di decisioni.

Superati `make check`, `make test-e2e`, `make vuln`, compilazione Swift, 13 test
Swift e verifica della firma ad hoc. Controllate le viste SwiftUI in una finestra
di prova, con menu normale e incerto e grafici a 24 ore e 7 giorni. Verificati
il processo dell’app e la ripresa della stima salvata dopo il riavvio del servizio.
Dopo la PR #3, superati anche i controlli Go e i 15 test Swift con autenticazione.
Il servizio locale ha rifiutato la richiesta priva di token con HTTP 401. Il client
Swift ha caricato stato e grafici, e le letture di esempio del README sono
riuscite. Verificati i permessi della cartella e del file e l’assenza del token
nel log del servizio. La prova end-to-end delle scritture usa una presa finta.

Il token è accessibile ad altri processi dello stesso utente e non autentica
il processo che ascolta sulla porta. Per comandare la presa rimane necessario
il consenso separato del proprietario.
