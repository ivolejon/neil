# Del 6 – Event-hooks och organisation-skills

## Syfte

Låta användare bygga egna policies utan att ändra Neils kärna.

## Status (completion note)

Del 6 är implementerad och verifierad i nuvarande kod. Denna plan beskriver det
kanoniska kontraktet och de medvetna avvikelserna från de ursprungliga
skisserna; fungerande beteende har inte byggts om.

- **Eventmotor och lifecycle.** `shared/events.jsonl` skriver atomiska events
  med `seq`, `at`, `actor`, `type` och avgränsad `payload`. Faktiska eventnamn:
  `run.started`/`run.finished`, `turn.started`/`turn.finished`/`turn.backoff`,
  `board.note`, `message.sent`/`message.delivered`/`message.acked`,
  `review.requested`/`review.responded`/`review.auto_outcome`,
  `merge.completed`, `recruit.requested`/`recruit.decided`,
  `retire.recorded`, samt runnerns `action.applied`/`action.rejected` och
  `hook.completed`/`hook.failed`.
- **Eventfilter.** `events` i config accepterar antingen ett domännamnspace
  (`run`, `turn`, `board`, `message`, `review`, `merge`, `recruit`, `retire`)
  eller en exakt eventtyp (t.ex. `turn.finished`, `retire.recorded`). Interna
  namnrymder (`action`, `hook`, `skill`) kan inte prenumereras på, så hooks kan
  inte trigga sig själva. `wake.events` och hookens/skillens egna `events`
  måste båda matcha.
- **Hook-protokoll.** Externa hooks och `command`-skills är vanliga
  executables/scripts (inget Pythonkrav) och körs bara när de uttryckligen
  anges i `hooks` eller `skills[].command`. De får ett JSON-event på stdin
  (`hook`, `actor`, `tick`, `events`) och skriver JSON Lines-actions på stdout.
  Timeout, `maxOutputBytes`, max antal actionrader (64), strikt JSON-parsning
  med okända fält avvisade och actionvalidering är inbyggda. Misslyckade,
  långsamma eller ogiltiga hooks loggas och registreras som
  `hook.failed`/`action.rejected` men stoppar aldrig körningen.
  Hooks får en sista event-driven drain efter att loop-goroutinen har stannat
  men innan finalisering, så att sena turn/review/merge/retire-events inte
  tappas.
- **Kanoniska actions.** `board_note`, `message`, `recruit`, `retire`,
  `stop_turn` och `log` är de enda accepterade actionnamnen. Runnern validerar
  och applicerar dem under hookens `skill:<namn>`-identitet.
- **Miljö och säkerhetsgräns.** Hooks får `NEIL_REPO` (repo-roten, även
  arbetskatalog), `NEIL_SKILL` (konfigurerat namn), bakåtkompatibla
  `NEIL_HOOK` samt `PWD`. Alla ärvda `NEIL_*`-variabler strippas, inklusive
  `NEIL_RUN`, `NEIL_AGENT`, `NEIL_SLOT`, `NEIL_ACCOUNT` och
  `NEIL_USAGE_FILE`, så en hook kan inte köra agent-CLI:t som en agent eller
  skriva delade loggar/usage direkt. Skill-/system-principals kan inte skicka
  som agent, ändra agentidentitet eller retired: `skill/system cannot change
  agent identity`.
- **Trusted config.** Externa kommandon är opt-in och körs med användarens
  rättigheter. När en extern hook/command-skill är konfigurerad skriver runnern
  en tydlig varning till progressutdatan. En körning utan hooks/commands beter
  sig som tidigare och skriver ingen varning. Dokumenterat i README under
  "Events and the opt-in skill loop".

### Medvetna avvikelser från ursprunglig plan

- Planens exempel `board.write` och `message.send` är inte kanoniska och
  införs inte som alias (det skulle tysta dölja trasiga configs). Använd
  `board_note` respektive `message`; README dokumenterar kontraktet.
- `NEIL_RUN` exponeras medvetet inte för hooks av säkerhetsskäl. `NEIL_REPO`
  och `NEIL_SKILL` tillhandahålls; `NEIL_HOOK` behålls som kompatibelt alias.
- Det finns ingen separat `hooks.enabled`-nyckel. Opt-in är att uttryckligen
  lista en hook eller command-skill i trusted config; detta bevarar befintliga
  konfigurationer och standardkörningar utan hooks.
- `run.finished` skrivs vid finalisering efter att skill-loopen stängts och
  dispatcheras därför inte till externa hooks. Den finns i eventloggen och
  dashboarden; hooks som behöver run-start kan prenumerera på `run` eller
  `run.started`.

## Actionexempel (kanoniskt)

```json
{"action":"board_note","noteType":"OBSERVED","text":"CI is green | evidence=hook"}
{"action":"message","to":"team","text":"Coverage increased"}
{"action":"retire","agent":"agent-3","reason":"duplicate claim"}
```

`board_note` kräver giltig `noteType` och board-validerad text; `retire` från
en skill/system-principal avvisas med `skill/system cannot change agent identity`.

## Säkerhet

- Hooken får inte skicka meddelanden som en annan agent.
- Hooken får inte skriva utanför sina uttryckliga rättigheter; runnern äger
  appliceringen och skriver delade loggar/events.
- Externa hooks körs bara om användaren aktiverat dem i trusted config.

## Test

- Enhetstester: timeout, outputgräns, actionvalidering, actionnamn och
  eventfilter (`internal/store/actions_test.go`,
  `internal/runner/config_test.go`).
- Integrationstester: hook som skickar board-/meddelande-/log-actions,
  identitets- och actionavvisning, events på stdin, miljökontrakt och
  trusted-config-varning (`internal/runner/runtime_test.go`).
- Hook-lifecycle och filter: hook som observerar run/turn/board/message/review/
  recruit/merge/retire inklusive final drain
  (`internal/runner/runtime_hooks_lifecycle_test.go`).
- En hook som hänger, kraschar eller spammar stdout blockerar inte runnern
  (`TestHookFailuresAreBoundedAndDoNotStopRun`).
- Race-test av eventlogg, skill-loop och hook-actions
  (`internal/runner/runtime_race_test.go`).
