# Opt-in container-sandbox för agenter

Status: Faser 1–4 implementerade. Fas 5 verifierad för Docker Desktop 4.93.0 (240920) på Apple Silicon med `none` och `allowlist`, efter byte från `flock` till atomiska låskataloger för dessa runs. Verifierade Desktop-builds hålls i en lista; andra builds kräver uttrycklig opt-in och redovisas som overifierade. Ersätter den parkerade `11-sandbox-senare.md` som togs bort i `a4c104a`.

## Bakgrund

Dagens körning (`sandbox.mode: "off"`, standard) startar varje agent som ett vanligt kommando på värden:

- Adaptern körs med `cmd.Dir = agents/agent-N/checkout` men ärver hela värdens filsystem och nätverk. `runAdapter` filtrerar bara bort gamla `NEIL_*`, `PWD` och `PATH`; övriga miljövariabler (inklusive API-nycklar och andra hemligheter i skalets miljö) följer med in i agenten.
- `checks` körs på värden via `/bin/sh -c` och ärver i praktiken hela värdens miljö. Den kör godtycklig kod från målrepot (tester, byggskript) med användarens fulla rättigheter.
- Dedikerade reviewers är "read-only" genom promptinstruktion och en ospelbar `pushurl`, inte genom en teknisk gräns.
- `neil`-binäret läggs som en symlink i `<run>/shared/bin/neil` och agenterna anropar det (med `NEIL_RUN`, `NEIL_AGENT`, `NEIL_USAGE_FILE`) för `check`, `review`, `recruit`, `retire` och `finish`.

Det gamla planutkastet sa: opt-in, `off` som standard, container bara som uttryckligt val, nätverksallowlist med loggning, och kalla det inte en säkerhetsgräns förrän den är verifierad per plattform. Det står fast. Förutsättningen "del 8 (persistens) ska vara klar" utgår, eftersom den delen parkerades med beslutet att run-arkiv/resume inte behövs. Det som ersätter den är att run-katalogen redan är självständig och att värden fortsätter äga all logg- och git-skrivning.

## Mål

1. En agent (adapter, och senare de checks den utlöser) kan köras i en container utan åtkomst till värdens filsystem utanför run-katalogen, utan värdens miljö och med kontrollerad nätverkstrafik.
2. Beteendet med `sandbox.mode: "off"` är oförändrat, bit för bit.
3. Inga nya standardberoenden: Docker är opt-in och ett saknat Docker ger ett tydligt fel, aldrig tyst fallback till lokal körning.
4. Plattformsstöd är verifierat och uttalat: Linux först, macOS bara när det är testat, aldrig påstått utan belägg.

## Icke-mål

- Skydda värden mot en agent som manipulerar boarden, loggarna eller git-historiken. Containern ändrar inte att runnern litar på agentens protokollskrivningar och commits. Det är ett separat spår.
- Sandboxa hooks och externa skills. De är operatörens betrodda automation och körs fortsatt på värden.
- Ersätta Docker. Inget Kubernetes, inga fjärrkörningar, ingen microVM i denna plan.
- Bygga images automatiskt från målrepot i första versionen.

## Konfiguration

Nytt toppnivåfält `sandbox`, med samma strikta okända-fält-validering som `review`:

```json
{
  "sandbox": {
    "mode": "docker",
    "image": "ghcr.io/me/neil-dev@sha256:...",
    "network": "none",
    "cpus": 2,
    "memoryMb": 4096,
    "pidsLimit": 512,
    "readOnlyMounts": [
      { "host": "~/.pi/agent", "container": "/home/neil/.pi/agent" }
    ],
    "env": ["ANTHROPIC_API_KEY"]
  }
}
```

Regler:

- `mode`: `"off"` (standard) eller `"docker"`. Okänt värde avvisas.
- `image`: krävs när `mode` är `"docker"`. Måste finnas lokalt (`docker image inspect`) och vara pinnad per digest i dokumentationen; ingen automatisk pull i första versionen.
- `network`: krävs uttryckligen när `mode` är `"docker"`, inget tyst defaultval med säkerhetskonsekvens. Värden: `"none"`, `"bridge"` eller senare `"allowlist"`.
- `cpus`, `memoryMb`, `pidsLimit`: positiva heltal med rimliga tak. Standardvärden dokumenteras och gäller bara sandboxade turner.
- `env`: namn på värdvariabler som uttryckligen förs in i containern. Allt annat filtreras bort; containern får bara `PATH`, `HOME` (tmpfs), `LANG`, `TERM`, `NEIL_*`.
- `readOnlyMounts`: uttryckliga read-only-mountar för agent-CLI:ns konfiguration och autentisering. Varje host-sökväg måste existera och får inte vara Docker-socketen eller en förälder till run-katalogen eller målrepot. Mountade sökvägar är läsbara för agenten; det ska stå i dokumentationen.
- `sandbox`-inställningarna skrivs in i `run.json` (mode, image-digest, network, resursgränser, om gränsen är verifierad) så att en körning går att granska i efterhand.

## Design

### Samma absoluta sökvägar inuti containern

Run-katalogen bind-mountas read-write på exakt samma absoluta sökväg inuti containern. Då förblir `NEIL_RUN`, `NEIL_AGENT`, `NEIL_USAGE_FILE`, `agents/agent-N/checkout`, `shared/team.git`, `shared/bin` och alla promptsökvägar giltiga utan översättning. Inget behöver läras om i promptar, `neil`-CLI eller dashboardens live-läsning, som fortsätter läsa checkouts från värden.

Målrepot och värdens hemkatalog mountas inte. Det är bara run-katalogen och uttryckligen listade `readOnlyMounts` (plus eventuell build-cache, se nedan) som syns.

### En container per turn

Containern skapas och tas bort per adapterturn med `docker run --rm`, unikt namn och labels (`neil.run`, `neil.agent`, `neil.turn`). Checkout, git-historik och loggar ligger kvar i run-katalogen mellan turner, så ingen state behöver leva i containern. Det ger enkel städning och undviker orphankontainrar.

Grundläggande härdning i körkommandot:

- `--user <uid>:<gid>` matchar värden så att bind-mountade filer får rätt ägare.
- `--read-only` rootfs med `tmpfs` för `/tmp` och `HOME`.
- `--cap-drop ALL --security-opt no-new-privileges`.
- `--pids-limit`, `--memory`, `--cpus` enligt config.
- Ingen mount av Docker-socketen, aldrig `--privileged`, aldrig `--network host`.
- `PATH` i containern pekar inte på `<run>/shared/bin` (där värdsymlinken kan vara en dangling macOS- eller värdbinär). Se nästa avsnitt.

Timeout och avbrott: `docker run`-klientens processgrupp dödar inte containern. Vid timeout eller cancel tar runnern bort containern via namn/label (`docker rm -f`) och väntar in resultatet. Vid runstart städas eventuella kvarlämnade containrar med samma `neil.run`-label.

### `neil`-binäret och versionskontroll

Agenterna anropar `neil` inuti containern, så containern behöver ett Linux-binär av samma version som runnern. Värdsymlinken i `shared/bin/neil` fungerar inte (den pekar på en macOS- eller värdbinär). Därför:

- Imagen ansvarar för att ha `neil` på `PATH` (dokumenterad Dockerfile med release-binär).
- Vid runstart, innan första agenten startar, verifieras i containern att `neil version` (eller motsvarande versionsutskrift) matchar runnerns version samt att `git` och `/bin/sh` finns. Avvikelse ger fail closed med åtgärdbart fel.
- Imagen ska matcha värdens arkitektur (linux/amd64 eller linux/arm64); kontrolleras via `docker image inspect`.

### Checks

Checks kör godtycklig kod från målrepot och är därför en minst lika viktig yta som agentens skal. När sandbox är på ska både runnerns checks (auto-merge, `neil finish`, `neil merge`) och agentens `neil check` köras i en container från samma image, mot integration-/review-checkouten i run-katalogen. Eftersom `neil`-CLI:et körs inuti containern redan idag när agenten anropar det, blir det konsekvent först när även runnerns egen checkkörning går genom containern.

Build-cache: när `buildCacheDir` är satt mountas den redan validerade, repo-scopade katalogen read-write på samma absoluta sökväg, och `NEIL_BUILD_CACHE_DIR` fungerar oförändrat. Cachetrust-reglerna (utanför repo och run-katalog, `0700`, inte grupp/värld-skrivbar) gäller oförändrat.

### Nätverk

`network` är ett uttryckligt val:

- `"none"`: ingen utgående trafik alls. Fungerar för adaptrar och checks som inte behöver nätverk, och för tester av gränsen.
- `"bridge"`: vanlig Docker-bridge, alltså full utgående trafik. Ska dokumenteras som "isolering utan nätverkspolicy", inte som nätverksgräns.
- `"allowlist"` (egen fas): utgående trafik endast via en proxy med domänallowlist och loggning av blockerade försök. Teknisk inriktning: containern körs på ett internt Docker-nät (`internal: true`) med bara en proxy-sidecar ansluten; proxyn har utgående trafik och nekar allt utom allowlistade hostar (CONNECT/SNI), och skriver blockerade försök till runnerns logg och events (`sandbox.network.blocked`). Modell-API:ts hostar måste kunna allowlistas, annars är `allowlist` oanvändbart för vanliga adaptrar. Detta är den enda delen som ger en verklig nätverksgräns och ska verifieras separat innan den kallas det.

### Vad sandboxen inte skyddar mot

Ska stå i dokumentationen, inte bara här:

- En container delar kernel med värden. Det är en isoleringsgräns mot filsystem, miljö och nätverk, inte mot en container-escape. Rootless Docker rekommenderas; Docker-socketen på värden är root-ekvivalent och mountas aldrig in.
- agenten kan fortfarande skriva boardinlägg, meddelanden, reviews och commits som runnern litar på.
- Allt som mountas in (`readOnlyMounts`, build-cache, run-katalogen) är läsbart för agenten.
- Hooks och skills körs på värden.

## Felhantering

- `mode: "docker"` utan fungerande Docker, saknad image, fel arkitektur eller fel `neil`-version stoppar runnet innan agenter startar, med ett fel som säger vad som saknas.
- Fel inuti en turn ger vanligt turnfel men aldrig fallback till lokal körning.
- `neil doctor` rapporterar Docker CLI, daemon, rootless eller rootful, image-digest och arkitektur, samt versions- och verktygsprobe i imagen.

## Test och verifiering

- Enhetstester för configparsning: okända fält, saknad `image`/`network`, ogiltiga resursgränser, avvisade mount-sökvägar (Docker-socket, förälder till run-katalog eller målrepo).
- Enhetstester med fake-`docker`-skript som fångar exakta argument: inga sockets, read-only rootfs, uid-matchning, filtrerad miljö, samma-sökväg-mountar, rensning vid timeout.
- Riktigt Docker-test (`NEIL_DOCKER_TEST=1 go test ./internal/sandbox -run TestRealDockerBoundary -v`). När testet har valts är saknad Docker eller misslyckade gränskontroller testfel, inte skip. Testet kör produktionsspärren och riktig Neil på värden och i containern. Vanliga tester täcker också att runner och värd-CLI vägrar använda en plattform eller ett run som inte verifierats.
- CI: enhetstesterna kör alltid. Den riktiga Docker-sviten kan köras i en separat jobb på ubuntu-latest när image finns tillgänglig eller byggs i testet; annars dokumenteras manuell verifieringskommandorad.
- Säkerhetsgränsen får bara kallas verifierad för de plattformar och den nätverksmodell som faktiskt har gått igenom testerna.

## Faser

1. **Config, validering och doctor.** Klar. `sandbox`-fältet, strikt parsning, `run.json`-metadata, `neil doctor`-probe. Ingen beteendeförändring.
2. **Adapter i container (Linux).** Klar. Per-turn-container, samma-sökväg-mount av run-katalogen, resursgränser, härdning, miljöfilter, `readOnlyMounts`, `neil`- och verktygsprobe, timeout- och orphanstädning, `network: "none"` och `"bridge"`. Integrationstester och dokumentation av vad gränsen täcker.
3. **Checks i container.** Klar. Runnerns checks, auto-merge och agentens `neil check` via samma image; build-cache-mount; cachetrust oförändrad.
4. **Nätverksallowlist med proxy och loggning.** Klar. Internt nät, proxy-sidecar, allowlist för modell-API och user-hostar, blockerade försök i logg/events, verifiering av att inget annat når ut.
5. **Plattformsverifiering och säkerhetsgenomgång.** Utförd på en Apple Silicon-konfiguration. Stödet är begränsat till den provade Desktop-versionen och nätverkslägena; varje run måste också klara sin egen låsprobe.

## Fas 5: macOS med Docker Desktop

Testmiljö: Mac15,6 (Apple M3 Pro), macOS 26.6.2 (25G83), Docker Desktop 4.93.0 (240920) med Engine 29.8.1 i kontext `desktop-linux`. Värden är `darwin/arm64` och imagen `linux/arm64`. Intel-Mac, andra versioner eller fildelningsbackends och bind-mount-prestanda testades inte. Befintligt Linux-stöd är oförändrat; sviten kördes inte på en separat Linux-värd i den här verifieringen.

| Kontroll | Resultat på den testade Macen |
| --- | --- |
| Samma sökväg för run-katalog på värd och i container | Godkänt med standard-`TMPDIR` (`/var/folders/.../T`), `/tmp` och `/private/tmp`. |
| UID/GID och Git | `--user 501:20`. Agenten skrev i checkout och run-katalog; värdens UID och filrättigheter stämde. macOS ärvde grupp från föräldrakatalogen (20 i standard-`TMPDIR`, 0 i `/tmp` och `/private/tmp`). Git status, commit, push och merge fungerade utan extra `safe.directory`. |
| Delade lås i `shared/locks` | `flock` och POSIX-filsystemlås via `fcntl` underkändes i båda riktningarna. Med `directory-v1` blockerades värdens och gästens riktiga `store.WithLock` av motpartens lås på alla tre sökvägar, inga samtidiga räknaruppdateringar försvann, och värd och gäst vägrade ta över låset efter att gästen hade dödats. |
| Agent och checks | Den omonterade testfilen och ej vidarebefordrade värdvariabler var osynliga; explicit `sandbox.env` nådde agenten. Värdinitierade checks och riktiga `neil check` och `neil merge` med `NEIL_SANDBOX_INNER=1` körde checks i Linux och skrev till samma build-cache. Merge använde en ny Git-tree och kunde inte återanvända föregående checkresultat. |
| `none` | Direkt HTTPS till en känd publik IP och extern DNS-uppslagning nekades. Samma HTTPS-mål var nåbart med vanlig Docker-bridge. |
| `allowlist` | Proxy-sidecaren startade på ett internt nät med separat bridge-anslutning. HTTPS till `example.com` passerade, `blocked.invalid` fick CONNECT 403 och loggades i `shared/sandbox-network.jsonl`. Direkt HTTPS utan proxy och extern DNS-uppslagning nekades. Det här är testade vägar, inte ett bevis för alla former av nätverkstrafik. |
| Timeout/avbrott | Båda avbröt bevisligen startade agentcontainrar. `docker ps -a --filter label=neil.run=…` var tom efter varje avbrott. Sidecar och internt nät försvann vid normal stängning. |
| Image och `neil doctor` | Riktig image med `/bin/sh`, `git` och `neil` för `linux/arm64` med samma version som värdbinären. `neil doctor` hittade dem och rapporterade den kontrollerade Desktop-versionen. Låsproben körs först vid run-start. |

Docker Desktop måste kunna dela run-katalogen och alla övriga bind-mount-källor (**Settings → Resources → File sharing**). Ingen extra delning behövdes i den testade installationen. `TMPDIR=/private/tmp` väljer den fysiska sökvägen istället för symlänken `/tmp` om den behövs för en mountdiagnos. Det gör inte att `flock` fungerar. Vid värdinitierade checks kan macOS returnera en kanonisk arbetskatalog under `/private/var` när run-katalogen monterats under `/var`. Neil mappar därför tillbaka sökvägen till den faktiska containermounten och nekar arbetskataloger utanför runnet.

Apple Silicon med Docker Desktop 4.93.0 (240920) tillåts i `none` och `allowlist`. Hela `neil run` med riktig produktionsbinär, kontrollerad agent, `neil check`, `neil merge` och patchutdata fungerade i båda lägena. `bridge` nekades och dess verifieringsflaggor var falska. Andra Desktop-buildar och Intel nekas som standard. Fler verifierade byggen läggs till i listan utan kodändring. Med `sandbox.allowUnverifiedDesktop: true` släpps ett annat Apple Silicon-bygge igenom efter samma runtime-probes, men `run.json` sätter `boundaryVerified` och `networkVerified` till false och utelämnar `dockerDesktopVerified`; värd-CLI kräver att daemonens bygge matchar det inspelade bygget.

Desktop-run använder en gemensam `directory-v1`-markör och atomiskt `mkdir` för låset. Värden verifierar båda låsriktningarna i den faktiska run-mounten före agentstart. Vid lyckad probe skrivs `lockProtocol`, `dockerDesktop`, `boundaryVerified` och `networkVerified` till `run.json`. Linux fortsätter med `flock`. De två protokollen använder samma namn: en äldre binär kan inte öppna en låskatalog som en skrivbar fil, och den nya kan inte ersätta en gammal låsfil med en katalog.

Låskataloger kan inte automatiskt släppas när en innehavare dödas. Neil tar aldrig över ett övergivet lås; utgången är timeout istället för osamordnade ändringar. Stoppa det gamla runnet och starta ett nytt. Ta inte bort låskatalogen eller protokollmarkören under pågående run.

## Öppna frågor

- Ska hooks och skills kunna sandboxas opt-in i ett senare steg, eller vara permanent utanför?
- Ska `readOnlyMounts` vara generella eller bara namngivna profiler (till exempel `agentConfig: "pi"`) för att minska risken för att någon mountar in för mycket?
- Ska `allowlist` tillåta godtyckliga domäner eller bara ett fast stöd för kända modell-API:er plus en uttrycklig lista?
- Vilka andra Docker Desktop-versioner och värdarkitekturer ska föras in i listan över verifierade byggen? Kan övergivna kataloglås hanteras operativt utan att en pågående skrivare kan kringgås?
