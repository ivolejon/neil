# Del 6 – Event-hooks och organisation-skills

## Syfte

Låta användare bygga egna policies utan att ändra Neils kärna.

## Leverabler

- Hooks på `run.start`, `turn.start`, `turn.end`, `board.entry`, `message`, `review`, `recruit`, `merge`, `retire` och `run.end`.
- JSON-event på stdin.
- JSON Lines med actions på stdout.
- Timeout, max output och miljö med `NEIL_RUN`, `NEIL_REPO` och `NEIL_SKILL`.
- Opt-in via trusted config.
- Inga Python-krav: hooks är vanliga executables eller inbyggda Go-skills.

## Actionexempel

```json
{"action":"board.write","type":"SYSTEM","text":"CI is green"}
{"action":"message.send","to":"team","text":"Coverage increased"}
{"action":"retire","agent":"agent-3","reason":"duplicate claim"}
```

## Säkerhet

- Hooken får inte skicka meddelanden som en annan agent.
- Hooken får inte skriva utanför sina uttryckliga rättigheter.
- Externa hooks körs bara om användaren aktiverat dem.

## Beroenden

- Del 1: eventmotor, actionvalidering och skillruntime.

## Acceptanskriterier

- En trasig hook stoppar inte körningen.
- Actions valideras innan de appliceras.
- Tydlig varning och dokumentation för trusted config.
- Hook-körning syns i runloggen.

## Test

- Enhetstester för timeout, outputgräns och actionvalidering.
- Integrationstest med en hook som skickar board- och meddelandeactions.
- Test att en hook som hänger inte blockerar runnern.
