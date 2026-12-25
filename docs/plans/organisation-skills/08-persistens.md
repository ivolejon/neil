# Del 8 – Run-arkiv och resume

**Status: Parkerad.** Beslut: run-arkiv/resume behövs inte i denna omgång; planen behålls som referens.

## Syfte

Dagens run-katalog ligger i en temporär katalog. Användare ska kunna spara, inspektera och återuppta en körning.

## Leverabler

- `neil run --run-dir <path>`.
- `neil runs` för att lista sparade körningar.
- `neil resume <run-dir>`.
- Arkivering av loggar, resultatbranch, usage och skillstate.
- Tydlig status för avbrutna turer: `aborted` eller `unknown`, aldrig påhittad liveness.

## Beroenden

- Del 1: events och persistent state.

## Acceptanskriterier

- En avbruten körning kan inspekteras utan att starta om agenter.
- Resume duplicerar inte redan mergade ändringar.
- Gamla run-kataloger utan ny state kan fortfarande läsas.
- Samtidig resume av samma run-katalog blockeras med lås.

## Test

- Integrationstest: avbryt mitt i en tur, verifiera status och resume.
- Test att board, meddelanden, team-repo och usage bevaras.
- Test att en redan mergad branch inte mergas igen.
