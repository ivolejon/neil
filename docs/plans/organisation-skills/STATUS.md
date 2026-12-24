# Status – organisation-skills

Översikt över vad som är klart och vad som återstår. Detaljer och acceptanskriterier finns i respektive delplan; denna fil uppdateras när en planpunkt eller uppföljning blir klar.

**Statusnyckel:** `Klar` = implementerad och mergad, `Pågår` = aktiv körning/PR, `Delvis` = vissa leverabler klara, `Planerad` = inte påbörjad, `Parkerad` = utanför aktuell plan.

Senast uppdaterad: 2026-12-24.

## Delar

| Del | Status | Underlag | Återstår |
| --- | --- | --- | --- |
| [1. Fundament](01-fundament.md) | Klar | PR #2: eventlogg, Go-skillruntime, config och actionvalidering | – |
| [2. Budget](02-budget.md) | Klar | PR #5 (usage/budget), PR #9 (live Pi-usage och kostnad under pågående turer) | – |
| [2.5 Review wake](02.5-review-wake.md) | Klar | PR #6 (väck idle reviewers, dedikerad fallback-reviewer), PR #14 (mindre redundanta reviewers och synliga utfall) | – |
| [3. Liveness](03-liveness.md) | Klar | PR #7: deadline, publish_nudge, idle/silence-watchdog och progress_digest | – |
| [4. Teamoptimering](04-teamoptimering.md) | Klar (kärna) | PR #12: normalisering, duplicate claims/recruits, retire-rekommendationer och status; PR #11: `recruit --help` | Uppföljningar nedan: teamstorlek, work slicing, rekryterade agenters claims/beroenden |
| [5. Wake](05-wake.md) | Klar | PR #15: startramp, rate-limit/backoff och tester | – |
| [6. Hooks](06-hooks.md) | Klar | PR #17 + PR #18: hook-protokoll, actions, miljö, trust-varning och dokumentation; completion note i [06-hooks.md](06-hooks.md) | – |
| [7. Specialistagenter](07-specialistagenter.md) | Pågår | Neil-körning `neil-2655256854` (tester-skill, `skillAgents`, dashboardprojektion) | Inväntar avslutad körning och PR/merge |
| [8. Persistens](08-persistens.md) | Planerad | – | `--run-dir`, `neil runs`, `neil resume`, arkiv |
| [9. Dashboard](09-dashboard.md) | Klar | PR #8/#13/#16 och reviewer-utfall från PR #14: usage, live usage-tidsserie, meddelandekarta, reviewer-utfall och ”Working on”; denna körning: opt-in `--show-code` diff-/Git-vy, skill-/hook-/watchdog-events och teststatusavstämning | – |
| [10. MCP](10-mcp.md) | Planerad | – | `neil mcp` över stdio |
| [Parkerat: sandbox](11-sandbox-senare.md) | Parkerad | – | Utanför aktuell plan |

## Uppföljningar

| Uppföljning | Status | Underlag | Återstår |
| --- | --- | --- | --- |
| Live tokens/kostnad under pågående turer | Klar | PR #9 | – |
| ”Over time” som realtidsuppdaterad tidsserie | Klar | PR #13 | – |
| `neil recruit --help` ska inte starta agent | Klar | PR #11 | – |
| Överflödiga auto-reviewers och synliga reviewer-utfall | Klar | PR #14 + uppföljning i 04 (aktiva peers prioriteras, reviewer avbryts vid resolved/superseded, rätt Working on-rad) | – |
| Teamstorlek: förstå och jämföra 4 vs 7 agenter | Planerad | [04-teamoptimering.md](04-teamoptimering.md) | Mätningar och beslutslogg |
| Ökad arbetsdelning inspirerad av Agensh | Delvis | Work inventory i prompt/INVENTORY; strukturerade work items med filer, beroenden, ägare och status (`neil work`); `recruit --status` visar claims, inventories och work items; granskningsprompt kontrollerar redan avgjorda requests | Semantisk claim-kontroll, mätningar |
| Rekryterade agenters claims och beroenden | Delvis | [04-teamoptimering.md](04-teamoptimering.md) avsnitt 5 | Klart: självständiga uppdrag och utföraren äger claim i prompten. Kvar: mät väntetider/beroenden och undvik dubbelgranskning av vanliga rekryterade granskare |

## Rutin

När en PR slutför en planpunkt: uppdatera statusen här och i översiktstabellen i [README.md](README.md), samt lägg gärna en kort completion note i delens planfil om något avviker från originalplanen.
