# ABOUTME: Facts measured on the water heater with the plug always on (December 2026), before writing the service
# ABOUTME: Physics, plug protocol, measured cycles without dates or clock times, and what the plug alone can and cannot observe

# Misure e fatti di partenza (dicembre 2026)

Fatti raccolti con un registratore a scaldabagno sempre acceso, prima di scrivere il servizio.
Niente nomi di persone, indirizzi, identificativi, date o orari della casa: quelli stanno nella
configurazione e nei dati locali, fuori dal repository.

## Impianto

- Scaldabagno elettrico da 80 L, termostato ad asta senza elettronica, manopola al massimo (circa 90 °C).
- Resistenza da circa 1,24 kW misurati. Riscalda 80 L di circa 13,3 °C all'ora.
- Capacità termica: 80 L × 1,163 Wh/(L·K) = circa 93 Wh/K. Serbatoio pieno a 90 °C con acqua in entrata a 15 °C: circa 7 kWh.
- L'asta del termostato sta in basso, vicino all'ingresso dell'acqua fredda: con il serbatoio pieno un prelievo fa ripartire la resistenza in 2-3 minuti.
- L'acqua fredda arriva da un tubo esterno non coibentato, quindi la sua temperatura segue quella dell'aria. Usiamo un sensore esterno come stima.
- Docce con miscelatori termostatici a circa 38 °C: un litro di doccia costa 1,163 × (38 − T_ingresso) Wh.
- Tariffa monoraria: 0,3325 €/kWh tutto compreso.

## Presa

- Meross MSS210P con misura di potenza, API HTTP locale su `/config`, firma `md5(messageId + chiave + timestamp)`.
- La chiave dell'account Meross sta nel Portachiavi di macOS.
- Spazi dei nomi usati: `Appliance.System.All` (stato on/off in `all.digest.togglex[0].onoff`), `Appliance.Control.Electricity` (potenza in mW, tensione in dV, corrente in mA), `Appliance.Control.ConsumptionH` (Wh orari, ultime 24 ore). Per comandare: `Appliance.Control.ToggleX` con metodo `SET`.

## Cicli misurati (una selezione, in ordine di tempo)

| # | Durata | kWh | Pausa dal ciclo prima | Cosa era |
|---|---|---|---|---|
| 1 | 222 min | 4,56 | - | riempimento iniziale e una doccia |
| 2 | 13 min | 0,25 | 67 min | fine del riempimento |
| 3 | 115 min | 2,36 | 98 min | doccia lunga (circa 87 L a 38 °C) |
| 4 | 11 min | 0,23 | 284 min | dispersioni |
| 5 | 13 min | 0,26 | 233 min | dispersioni |
| 6 | 25 min | 0,51 | 28 min | lavaggi |
| 7 | 24 min | 0,49 | 96 min | lavaggi |
| 8 | 9 min | 0,18 | 162 min | dispersioni (confermato: nessun prelievo) |
| 9 | 27 min | 0,56 | 107 min | prelievo |
| 10 | 9 min | 0,19 | 151 min | dispersioni (confermato) |
| 11 | 10 min | 0,20 | 146 min | dispersioni (confermato) |
| 12 | 52 min | 1,09 | 4 min | doccia breve (circa 43 L a 38 °C) |

- Dispersioni a 90 °C, misurate da stacco a stacco: circa 54-60 W di notte, circa 73 W di giorno. Totale circa 1,3-1,75 kWh al giorno.
- Un giorno intero senza docce: 2,84 kWh, di cui circa 1,3 di dispersioni.
- Le due docce misurate insieme fanno circa 130 L a 38 °C: 3,5 kWh con acqua in entrata a 15 °C, 5,3 kWh vicino a 0 °C.

## Cosa si vede e cosa no con la sola presa

- Con la presa accesa e il serbatoio pieno, ogni prelievo fa ripartire la resistenza: i prelievi si vedono, e l'energia del ciclo successivo misura prelievo più dispersioni.
- Con la presa spenta, o mentre la resistenza sta già scaldando, un prelievo non si vede.
- L'unico istante in cui lo stato del serbatoio è certo è lo stacco del termostato (serbatoio pieno).

## Scheda per un'eventuale versione su microcontrollore

Waveshare ESP32-P4-Knob-Touch-AMOLED-1.75: ESP32-P4 con un ESP32 come coprocessore per il Wi-Fi, supporto ufficiale Arduino ed ESP-IDF (C/C++). TinyGo ha un supporto iniziale al P4 da dicembre 2026; esp-hal (Rust) ha un target P4 con copertura non chiara. Decisione rimandata.
