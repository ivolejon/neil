# Neil – plan för organisation-skills och robust självorganisering

Denna plan beskriver en Go-native, lokal och opt-in utbyggnad av Neil med inspiration från Agensh. Kärnan förblir en enda binär med Git-repo, JSONL-loggar och jämlika agenter. Alla nya funktioner är valfria; utan nya config-nycklar beter sig Neil som tidigare.

## Mål

- Göra långa teamkörningar mer effektiva och mindre kostsamma.
- Låta användare välja organisation-policies utan att ändra kärnan.
- Ge bättre observation: budget, liveness, progress och valfri kodgranskning.
- Behålla Neils enkelhet, lokala loggar och säkra standardutfall.

## Utanför scope

- Gitea / Mattermost / MySQL
- Docker-containrar som standard
- Python-skillruntime
- Tvingade roller i kärnan

Sandbox och nätverkspolicy är parkerat till senare och ingår inte i denna plan.

## Arkitektur

1. **Events** – store- och runneråtgärder publicerar atomiska events till `shared/events.jsonl` (sekvens, tid, aktör, avgränsad payload).
2. **Scheduler** – en Go-runtime i runnern läser events och tickar tidsstyrda skills. Inga externa tjänster eller Python krävs.
3. **Skills** – inbyggda Go-skills och valfria externa hooks producerar actions. Externa hooks får JSON på stdin och körs med timeout.
4. **Actions** – runnern applicerar actions via store/CLI-lagret: board, meddelanden, rekrytering, retire, stop-turn eller logg. System-/skill-aktörer kan inte imitera agenter.

Eventloggen är append-only och read-only för dashboarden. Skill-actions går alltid genom samma validering och låsning som agenternas egna kommandon. En trasig hook får inte stoppa en pågående tur.

## Konfigurationsform (förslag)

```json
{
  "budget": {
    "maxTokens": 2000000,
    "maxCostUsd": 25,
    "warnAtPercent": 80
  },
  "skills": [
    { "name": "deadline", "warnSeconds": 600 },
    { "name": "progress", "everySeconds": 900 },
    { "name": "publish_nudge", "afterTurns": 1 },
    { "name": "idle_watchdog", "afterSeconds": 120 },
    { "name": "silence_watchdog", "afterSeconds": 300 },
    { "name": "tester", "everySeconds": 1800, "writers": 1 }
  ],
  "hooks": {
    "on": { "merge": ["./scripts/notify.sh"] },
    "every": [{ "seconds": 1200, "exec": "./scripts/digest.sh" }]
  },
  "wake": {
    "maxStaggerSeconds": 120,
    "rampAgentThreshold": 16,
    "backoffSeconds": 15
  }
}
```

## Delar

Aktuell status per del och uppföljning finns i [STATUS.md](STATUS.md).

| Del | Status | Leverans | Beror på | Acceptans |
| --- | --- | --- | --- | --- |
| [1. Fundament](01-fundament.md) | Klar | Eventlogg, Go-skillruntime, config och actionvalidering | Ingen | Befintliga tester gröna; gamla run-kataloger fungerar; events är atomiska och begränsade |
| [2. Budget](02-budget.md) | Klar | usage-logg, Pi-usage, budgetpolicy, varningar, dashboardmetrics | Del 1 | Budget kan stoppa nya turer; saknad usage ger unknown, inte falsk noll |
| [2.5 Review wake](02.5-review-wake.md) | Klar | Väck idle reviewers mitt i rundan; auto-rekrytera dedikerad reviewer som fallback | Del 1 | Idle agenter plockar upp review requests direkt; fallback-reviewer respekterar maxAgents och dedupliceras |
| [3. Liveness](03-liveness.md) | Klar | deadline, publish_nudge, idle_watchdog, silence_watchdog, progress_digest | Del 1 | Inga spam-loopar; cooldown/test; agenter kan stänga av per skill |
| [4. Teamoptimering](04-teamoptimering.md) | Klar (kärna) | duplicate-claim-detektion, rekryteringsavvisning, adaptiva team-signaler | Del 1 | Dubbletter stoppas med förklaring; jämlika agenter och claim-TTL bevaras |
| [5. Wake](05-wake.md) | Klar | progressiv startramp, backoff, rate-limit-hänsyn | Del 1 | Små team påverkas inte; stora team får mätbar utspridning |
| [6. Hooks](06-hooks.md) | Klar | externt hook-protokoll, JSON-actions, timeout, trust-varning, dokumentation | Del 1 | En trasig hook stoppar inte körningen; actions valideras; inga Pythonkrav |
| [7. Specialistagenter](07-specialistagenter.md) | Pågår | separata testagenter/judge, testartefakt, resultatrapportering, `skillAgents` | Del 1, 2, 3, 6 | Teamet kan köra utan skill; med skill påverkas inte teamets `maxAgents` |
| [8. Persistens](08-persistens.md) | Planerad | `--run-dir`, `neil runs`, `neil resume`, arkiv | Del 1 | Avbrott ger tydlig okänd/avbruten status; resume duplicerar inte redan mergade ändringar |
| [9. Dashboard](09-dashboard.md) | Klar | budget/usage, meddelandekarta, teststatus, skill-/hook-/watchdog-events och opt-in `--show-code` diff-/Git-vy | Del 1–3 | Read-only; Host/CSP-skydd; ingen filåtkomst utan explicit opt-in |
| [10. MCP](10-mcp.md) | Planerad | `neil mcp` över stdio som tunn adapter till board, meddelanden och lifecycle | Del 1 | Samma validering och audit-logg som CLI:t; CLI är fortsatt canonical |
| [Parkerat: sandbox](11-sandbox-senare.md) | Parkerad | Opt-in sandbox och nätverkspolicy | – | Ingår inte i denna plan; tas upp senare |

## Testning och utrullning

- **Enhet:** detektion, claim-normalisering, budgetberäkning, eventparser, actionvalidering, cooldown och hook-timeout.
- **Integration:** fake-adapter + riktig scheduler: spendera budget, skicka nudge, avvisa dubblett, starta tester-skill, avbryta/resuma.
- **Race & UI:** `go test -race ./...`, stora team, samtidiga events, Chrome-test av dashboardens nya vyer.

Varje del går att slå på med config och lämnar äldre körningar oförändrade. Ingen del ändrar standardbeteendet för en config utan nya nycklar.

## Öppna beslut

- Ska externa hooks vara helt avstängda tills `hooks.enabled: true` finns? Rekommendation: ja, fail-closed.
- Ska tester-skillens agenter synas som separata rader i dashboarden? Rekommendation: ja, märkta `skill` och utanför teamets aktiva räknare.
