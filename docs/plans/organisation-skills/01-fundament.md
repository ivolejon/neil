# Del 1 – Fundament: events, Go-skillruntime och actions

## Syfte

Skapa ett gemensamt, säkert underlag som alla senare delar bygger på.

## Leverabler

- `shared/events.jsonl` med `seq`, `at`, aktör och avgränsad payload.
- Eventkällor för run, turn, board, message, review, merge, recruit och retire.
- Go-baserad skill-loop i runnern med ticker och eventprenumeration.
- Configstöd för `skills`, `hooks`, `budget` och `wake` med opt-in-semantik.
- Actionmodell och validering för:
  - boardanteckning,
  - meddelande,
  - rekrytering,
  - retire,
  - stop-turn,
  - logg.
- System-/skill-identitet som inte kan imitera en vanlig agent.

## Design

- Events skrivs atomiskt och är append-only.
- Runnern äger applicering av actions; hooks får inte skriva direkt i loggarna.
- Externa hooks får JSON på stdin och kan returnera JSON Lines med actions på stdout.
- En hook körs med timeout och begränsad output; fel loggas men stoppar inte körningen.
- Alla nya configfält är valfria och saknad config ger dagens beteende.

## Acceptanskriterier

- Befintliga tester är gröna.
- Gamla run-kataloger kan fortfarande läsas och spelas upp.
- Events är atomiska och innehåller inte prompts, stdout eller godtyckliga filer.
- En action från en skill kan inte utföra otillåten identitetsändring.

## Test

- Enhetstester för eventparser, actionvalidering och config.
- Integrationstest med fake-adapter och samtidiga events.
- Race-test av eventlogg och skill-loop.
