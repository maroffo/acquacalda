# ABOUTME: Phase 3 preparation for comparing online decisions with retrospective replay.
# ABOUTME: Reproducible, synthetic tests only. No changes to the service, policy or relay.

# Acquacalda, verifica della stima prima della fase 3

**Stato** Le fasi 1 e 2 sono confluite in `main` con le PR #1 e #2. Il servizio
resta in dry run. Questa verifica riguarda esclusivamente il simulatore di prova.

## Domanda

Quante docce resterebbero se il serbatoio seguisse esclusivamente le decisioni
disponibili al momento di ogni lettura? Il rapporto ricostruisce i prelievi a
partire dagli stacchi del termostato. Quando incorpora uno stacco, ricalcola
anche le decisioni successive all’inizio del prelievo. Alcune di quelle decisioni
possono quindi comparire nel rapporto senza essere mai state emesse in tempo reale.

## Riproduzione

Dalla radice del progetto eseguire il comando seguente.

```sh
go test ./internal/engine -run '^TestLive' -count=1 -v
```

Le prove usano soltanto dati sintetici. Il meteo è costante, il calendario è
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
aperto produrrebbe un falso allarme nel primo caso. La regola attuale, basata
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
- [ ] Concordare con il proprietario la gestione dell’incertezza e i criteri di accettazione.

## Proposta da valutare

Tenere separati lo storico ricalcolato e lo stato che ricorda le decisioni già
emesse. Durante un ciclo non concluso, distinguere una stima incerta da una
lettura vecchia e da un deficit accertato. Prima di cambiare il servizio
o le decisioni della fase 1 serve l’approvazione del proprietario. Restano
aperti l’autenticazione dell’API prevista dalla decisione 28 e il consenso
separato per qualsiasi comando reale.
