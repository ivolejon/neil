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
| [4. Teamoptimering](04-teamoptimering.md) | Klar | PR #12, #11, #25–#29: duplicate claims/recruits, retire-rekommendationer, `recruit --help`, auto-reviewer-race, claim-ägande, work inventory, work items och status | – |
| [5. Wake](05-wake.md) | Klar | PR #15: startramp, rate-limit/backoff och tester | – |
| [6. Hooks](06-hooks.md) | Klar | PR #17 + PR #18: hook-protokoll, actions, miljö, trust-varning och dokumentation; completion note i [06-hooks.md](06-hooks.md) | – |
| [7. Specialistagenter](07-specialistagenter.md) | Klar | PR #19: tester-skill, `skillAgents`, specialistisolering och dashboardprojektion | – |
| [8. Persistens](08-persistens.md) | Parkerad | Beslut: run-arkiv/resume behövs inte i denna omgång | – |
| [9. Dashboard](09-dashboard.md) | Klar | PR #8/#13/#16 och reviewer-utfall från PR #14: usage, live usage-tidsserie, meddelandekarta, reviewer-utfall och ”Working on”; denna körning: opt-in `--show-code` diff-/Git-vy, skill-/hook-/watchdog-events och teststatusavstämning | – |
| [10. MCP](10-mcp.md) | Klar | `neil mcp` stdio JSON-RPC-adapter med board-, meddelande-, claim-, recruit- och retire-tools via samma CLI-validering | – |
| [Parkerat: sandbox](11-sandbox-senare.md) | Parkerad | – | Utanför aktuell plan |

## Uppföljningar

| Uppföljning | Status | Underlag | Återstår |
| --- | --- | --- | --- |
| Live tokens/kostnad under pågående turer | Klar | PR #9 | – |
| ”Over time” som realtidsuppdaterad tidsserie | Klar | PR #13 | – |
| `neil recruit --help` ska inte starta agent | Klar | PR #11 | – |
| Överflödiga auto-reviewers och synliga reviewer-utfall | Klar | PR #14 + uppföljning i 04 (aktiva peers prioriteras, reviewer avbryts vid resolved/superseded, rätt Working on-rad) | – |
| Teamstorlek: förstå och jämföra 4 vs 7 agenter | Klar | [04-teamoptimering.md](04-teamoptimering.md) avsnitt 3: mätprotokoll och beslutslogg | Faktiska jämförelsekörningar görs operativt med valfritt `maxAgents` |
| Ökad arbetsdelning inspirerad av Agensh | Klar | Work inventory, strukturerade work items med filer/beroenden/ägare/status och tidsstämplar; `recruit --status` visar allt; granskningsprompt kontrollerar avgjorda requests; semantisk modellchecker medvetet ersatt av deterministiska kontroller enligt 04 | – |
| Rekryterade agenters claims och beroenden | Klar | 04 avsnitt 5 + work-items tidsstämplar: självständiga uppdrag, utföraren äger claim, beroenden blockeras i work items, granskare kontrollerar avgjorda requests och väntetider kan mätas | – |

## Rutin

När en PR slutför en planpunkt: uppdatera statusen här och i översiktstabellen i [README.md](README.md), samt lägg gärna en kort completion note i delens planfil om något avviker från originalplanen.
