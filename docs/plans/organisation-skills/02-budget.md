# Del 2 – Usage och budget

## Syfte

Neil räknar i dag turer och tid men inte tokens eller kostnad. Budgetar gör långa teamkörningar förutsägbara.

## Leverabler

- `shared/usage.jsonl` per agent, tur och modell med tokens, kostnad och källa.
- Pi-adaptern kan läsa usage från JSON-läge.
- Övriga adaptrar kan rapportera usage via ett valfritt `NEIL_USAGE_FILE`-protokoll.
- Config:
  ```json
  "budget": {
    "maxTokens": 2000000,
    "maxCostUsd": 25,
    "warnAtPercent": 80
  }
  ```
- Varning till boarden när budgeten närmar sig gränsen.
- Nya turer stoppas när budgeten är slut, med tydlig orsak i `run.json`.
- Dashboard visar kostnad/token per agent och över tid.

## Viktiga regler

- Saknad usage visas som `unknown`; den får inte tolkas som noll.
- Tidsbudget (`runTimeoutSeconds`) är fortsatt ett separat skydd.
- Budgetstopp ska inte låtsas vara ett agentfel; det är en uttalad run-policy.

## Beroenden

- Del 1: events, skillruntime och config.

## Acceptanskriterier

- En körning kan stoppas innan nya turer startar när budgeten är slut.
- Varningar sker med cooldown och syns på boarden.
- Dashboarden visar både känd och okänd usage korrekt.
- Gamla körningar utan usage fungerar oförändrat.

## Test

- Enhetstester för budgetberäkning, procentvarning och okänd usage.
- Integrationstest med fake-adapter som rapporterar usage.
- Test att budgetstopp bevarar patch/resultatbranch-regler.
