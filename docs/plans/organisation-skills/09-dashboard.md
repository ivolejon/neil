# Del 9 – Dashboard: budget, skills och valfri code view

## Syfte

Göra effektivitet, skill-aktiviteter och resultat enkla att granska.

## Leverabler

- Budget och usage per agent och över tid.
- Skill-events, teststatus och watchdog-åtgärder i tidslinjen.
- Valfri `--show-code`-vy för resultatbranchdiff.
- Code view visar endast committeda filer/diffar från base och team-main.
- Samma Host-/CSP-skydd och loopback-bindning som befintlig dashboard.
- Ingen exponering av prompts, stdout eller godtyckliga filer.

## Beroenden

- Del 1–3: events, budget och liveness.
- Del 8: persistenta run-kataloger för resume/arkivvy.

## Acceptanskriterier

- Dashboarden förblir read-only.
- Utan `--show-code` visas ingen kod.
- Med `--show-code` går det att granska diffen utan att checka ut branchen.
- Host-, CSP- och symlink-skydden är oförändrade.

## Test

- Go-tester för snapshot/API och säkerhetsgränser.
- Node-replaytest och Chrome-test av nya vyer.
- Test att kod inte läcker när flaggan är avstängd.
