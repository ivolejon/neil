# Del 7 – Valfria specialistagenter

## Syfte

Möjliggöra oberoende testning och liknande specialistuppgifter utan att tvinga roller på det vanliga teamet.

## Status (completion note)

Del 7 är implementerad och verifierad i nuvarande kod. Specialistagenter är
helt opt-in och en körning utan `tester`-skillen beter sig som tidigare.

- **Konfiguration och gränser.** Toppnivån `skillAgents` är ett separat tak
  för aktiva specialistagenter (standard 2, intervall 0–256) och räknas aldrig
  mot teamets `maxAgents`; `0` tillåter inga specialistagenter. `skills[]`
  stöder `builtin: "tester"` högst en gång per körning. Tester-fälten är
  `maxTurns` (standard 1, 1–100), `judge` (bool, standard false),
  `judgeTurns` (standard `maxTurns`, 1–100, kräver `judge: true`) och
  `turnTimeoutSeconds` (0,01–86400 sekunder; ärver skillens `timeoutSeconds`
  om satt, annars körningens `timeoutSeconds`). `intervalSeconds`/`events`
  styr när tester-skillen startar en testrunda; saknas båda körs den en gång
  på `run.started`. Okända fält, dubbletter, ogiltiga namn och värden utanför
  gränserna avvisas vid configparsning med tydligt fel, och tester-fälten
  avvisas på andra builtins.
- **Egen miljö och turn-budget.** Varje specialistagent får egen identitet
  (`skillName` i identities.jsonl), egen checkout
  (`skill-agents/<agent-N>/checkout`) klonad från teamets `main`, egen
  testkatalog (`skill-agents/<agent-N>/tests`), egen turn-budget (`maxTurns`,
  för judge `judgeTurns`) och egen tur-timeout. `skillAgents` begränsar antalet
  samtidigt körande specialistorkestreringar (testagent + eventuell judge i
  sekvens) oberoende av `maxAgents`; `0` loggar en skip och emitrar
  `skill.skipped`. Vanliga teamagenter behåller samma rättigheter och samma
  regler för claims, rekrytering, review, merge och checks. En trasig eller
  över-budget specialisttur loggas och begränsas utan att stoppa den vanliga
  teamkörningen; tester-skillen emitrar `skill.started`/`skill.finished`/
  `skill.failed`/`skill.skipped`, och `run.json` redovisar `skillAgents`,
  `skillAgentsUsed`, `skillTurns` och `skillTurnsByAgent`.
- **Säkerhetsgräns.** Specialistens checkout har `remote.origin.pushurl`
  satt till en obefintlig lokal väg så att push är avstängt; den kan inte
  ändra teamets checkouts eller merged `main` och retired automatiskt när dess
  begränsade turer tar slut. CLI:t
  blockerar `claim`, `recruit`, `review request`, `review approve`,
  `review changes` och `merge` för specialistidentiteter med ett tydligt fel
  (`specialist agent agent-N may only test and report`). Den får läsa,
  köra tester, skriva boardanteckningar/meddelanden, rapportera testresultat
  och retired.
- **Resultatrapportering.** Specialistprompten ber testagenten/judgen att
  föredra strukturerad rapportering med `neil test report` och behålla större
  artefakter i sin egen testkatalog (artefaktväg relativ till run-katalogen).
  `neil test report --suite ... --status
  passed|failed|error|skipped [--summary ...] [--artifact ...] [--skill ...]
  [--role tester|judge] [--head ...]` skriver en avgränsad rad till
  `shared/test-results.jsonl` (`id`, `at`, `agent`, `skill`, `role`, `suite`,
  `status`, `summary`, `artifact`, `head`). Utelämnad `--skill` ärver den
  aktiva specialistidentitetens `skillName`; en uttrycklig flagga överstyr.
  `--role` anges fortsatt explicit av specialistprompten. Resultatet
  publicerar via den kanoniska
  actionvägen en `TEST_RESULT`-boardanteckning
  (`test suite=... status=... | evidence=...`), ett teammeddelande med
  resultat-ID, suite, status, agent, summary och artefaktväg samt eventet
  `skill.test_result`. `neil test list` läser resultaten. Artefaktinnehåll
  stannar i specialistens egen testkatalog och kopieras inte till delade
  loggar, board eller dashboard; saknade resultatfiler i äldre körningar läses
  som tomma.
- **Dashboard.** Read-only snapshot projicerar `skillName` från
  identities.jsonl; specialistens lane märks `Skill · <namn>` och utesluts från
  teamets aktiva/totala räknare (dess usage syns separat). Snapshot projicerar
  även en avgränsad `testResults`-lista från `shared/test-results.jsonl`;
  panelen **Test results** visar statuschips och rader för suite, status,
  agent, roll, skill, head, ID, summary och artefaktens relativa metadataväg
  fram till vald tidpunkt, respekterar agentfokus och bidrar med ett
  resultatmått. Ogiltiga eller utanför-gräns-rader hoppas över. Äldre snapshots
  utan `skillName`/`testResults` och körningar utan tester-skillen renderas
  oförändrat (`No results yet`). Dashboarden serverar aldrig artefaktinnehåll.
- **Kompatibilitet.** `skillAgents`, tester-entryn och dess fält är valfria.
  En config utan `skills`/`hooks` startar ingen skill-loop och inga
  specialistagenter; äldre configs, äldre run-kataloger och befintliga
  liveness-/hook-skills fortsätter fungera oförändrat.

### Medvetna avvikelser från ursprunglig plan

- Planens skiss `{ "name": "tester", "everySeconds": 1800, "writers": 1 }`
  är inte configformatet. Den implementerade entryn använder `builtin:
  "tester"` tillsammans med de befintliga triggerfälten
  `intervalSeconds`/`events` och de tester-specifika fälten ovan; `writers`
  och `everySeconds` införs inte som alias.
- `skillAgents` har standard 2 i stället för att kräva explicit värde. Taket
  är inert utan en tester-entry och kan sättas till 0 för att stänga av
  specialistagenter.
- Judge är valfri (`judge: false` som standard) och får samma typ av egen
  testmiljö/rapportering med `role: "judge"`.

## Leverabler

- En valfri **tester**-skill som startar separata testagenter och en eventuell judge.
- Egen prompt, egen checkout/testkatalog och egen turn-budget.
- Testartefakt och resultatrapportering via board/meddelanden.
- Separat `skillAgents`-tak som inte räknas mot teamets `maxAgents`.
- Vanliga teamagenter förblir jämlika.

## Konfiguration (förslag)

```json
{
  "skills": [
    { "name": "tester", "everySeconds": 1800, "writers": 1 }
  ]
}
```

## Beroenden

- Del 1: skillruntime och actions.
- Del 2: budget för testagenternas usage.
- Del 3: liveness för långa testpass.
- Del 6: hooks/actionmodell.

## Acceptanskriterier

- Teamet kan köra helt utan specialistagenter.
- Med tester-skillen påverkas inte teamets `maxAgents`.
- Testagenter kan inte ändra teamets checkouts eller merged main utanför tillåtna actions.
- Resultatet från testagenterna syns i dashboarden och på boarden.

## Test

- Integrationstest med fake testagent som publicerar en testsvit.
- Test att `skillAgents`-taket respekteras.
- Test att tester-skillen kan stängas av och att körningen då är oförändrad.
- Enhets- och CLI-tester för testresultat, board-/meddelandeprojektion och
  specialistens blockerade kommandon (`claim`, `recruit`, `review`, `merge`).
- Dashboardtester (Go och `node --test internal/dashboard/replay_test.cjs`) för
  `skillName`-projektion, `Skill ·`-märkning och uteslutna teamräknare samt
  oförändrade äldre snapshots.
- Race-tester för berörd runner-/runtime-kod (`go test -race`).
