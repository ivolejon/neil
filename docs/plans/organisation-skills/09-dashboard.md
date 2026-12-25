# Del 9 – Dashboard: budget, skills och valfri code view

## Syfte

Göra effektivitet, skill-aktiviteter och resultat enkla att granska.

## Leverabler

- Budget och usage per agent och över tid.
- Skill-events, teststatus och watchdog-åtgärder i tidslinjen.
- Meddelandekarta synkad med live/replay: se vem som pratar med vem och vilka meddelanden som fortfarande väntar på leverans eller kvittens.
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

## Meddelandekarta

Inspireras av [Agenshs communications-vy](https://github.com/microsoft/Agensh/raw/main/demo/agensh_demo_1024.gif), men optimera för Neils mindre team. Visa stabila agentnoder och riktade länkar för direktmeddelanden. Ge `team` en egen nod så att en broadcast inte ser ut som flera separata meddelanden.

- Rita meddelanden i valt tidsfönster fram till replaymarkören. Gruppera flera meddelanden per riktning och visa antalet.
- I live-läge ska varje nytt skickat meddelande rita en ljus linje som snabbt växer från avsändaren till mottagaren (cirka 300–500 ms) och sedan tonar bort. Teammeddelanden animeras till teamnoden. Animera när dashboarden tar emot den nya händelsen, utan att vänta på leverans eller kvittens. Vid många samtidiga meddelanden kan pulser längs samma länk slås ihop.
- Första laddningen, omläsning av samma händelse-ID och hopp i replay ska inte trigga pulser. Vid minskad rörelse visas en kort statisk markering i stället.
- Klick på agent eller länk filtrerar meddelandelistan. Visa avsändare, mottagare, tid och faktisk status: skickat, levererat eller kvitterat. Visa inte en senare kvittens om replaymarkören står före den. Om ett äldre loggformat saknar tid för en statusövergång, visa hellre okänd status än att gissa.
- Återanvänd dashboardens replaykontroller och befintliga data där de räcker. Behåll läsbar lista som alternativ på liten skärm, stöd tangentbord och minskad rörelse, och håll vyn read-only.
- Test: inkommande och utgående länkar räknas separat, ett teammeddelande räknas en gång, och framtida meddelanden och kvittenser läcker inte in i historiken. En ny meddelandehändelse i live-läge ger en puls i rätt riktning; samma händelse renderad igen ger ingen ny puls.

## Realtidsuppdaterad usage-tidsserie

"Over time" visas som ett kumulativt diagram i stället för en rad per usage-record. Vänster axel är kända tokens och höger axel är känd kostnad i USD; varje ny usage-rad utökar de kumulativa linjerna. Diagrammet uppdateras i realtid under pågående turer och skärs av vid replaymarkören.

- Diagrammet visar bara record fram till vald tidpunkt i replay, så framtida rader påverkar inte historiken.
- `unknown`-record och saknade turn-täckningar räknas aldrig som noll; de visas som täckningsmarkeringar under axeln och i förklaringen.
- Fokusfiltret gäller även diagrammet. En sista punkt markeras för aktuell tokens/kostnad, och diagrammet har en läsbar textbeskrivning för skärmläsare.
- Tester täcker liveuppdatering, replayavskärning, okänd täckning och skalning.


## Genomförande och avstämning (completion note)

Status: implementerad i denna körning (backend, frontend, tester och dokumentation).

### Leverabler och avstämning

- **Budget/usage per agent och över tid:** redan på main (PR #8/#13) med liveuppdatering, kända/okända värden och replayavskärning. Behålls oförändrat.
- **Teststatus:** redan på main som dedikerad **Test results**-panel och metric från `shared/test-results.jsonl`; artefaktinnehåll visas aldrig. Behålls oförändrat.
- **Skill-events, hooks och watchdog-åtgärder:** kompletterat. Dashboarden projicerar nu en begränsad, vitlistad delmängd av `shared/events.jsonl` till befintliga `events` med typerna `skill` (skill-/hooklivscykel samt testresultat) och `action` (`action.applied`/`action.rejected`, inklusive watchdog- och hook-åtgärder). Endast kända skalärfält (skill-/hooknamn, roll, agent, resultat-ID, suite/status, antal events/actions, actiontyp, target och bounded reason) används; payloadtext, prompter, stdout/stderr och okända nycklar ignoreras. Äldre körningar utan `shared/events.jsonl` är oförändrade. Watchdog-åtgärder visas i aktivitetsvyerna via skill-aktören och target; `shared/events.jsonl` saknar ett separat builtin-fält, så ingen ny loggning eller gissning införs.
- **Meddelandekarta och usage-tidsserie:** redan på main enligt avsnitten ovan. Behålls oförändrat.
- **Opt-in `--show-code` / code-diff:** kompletterat. `neil dashboard [--show-code] <run-directory>` (flaggan får stå före eller efter katalogen) slår på `snapshot.code`. Utan flaggan finns ingen `code`-nyckel i snapshot/API och ingen Git-data läses. Med flaggan visas committed diff från `run.json.base` till `shared/team.git` `refs/heads/main`, filer med status/radantal, commits med författare och filer, contributors per författare samt branches med `main`/`merged`, branch-commits, aggregerade filer och contributors.
- **Git-/kodinteraktionsvy (Agensh-inspirerad):** committed branches/commits, filer och contributors per agent/merge projiceras från den lokala team-repon; allt är read-only och opt-in.
- **Host-/CSP-/symlink-skydd:** oförändrade. Servern binder fortfarande endast loopback med exakt Host-kontroll och befintliga säkerhetsheaders. Team-repon läses bara när `shared/team.git` och dess fasta Git-kontrollvägar (HEAD, config, packed-refs, refs-träd, objects-kataloger och alternates) är riktiga kataloger/filer utan symlinks eller alternates; Git körs mot den validerade bare-repo-katalogen med sanerad miljö, avstängda hooks/external diff/textconv och begränsad utdata.

### Kontrakt för `snapshot.code`

När flaggan är av: `code` utelämnas helt. När flaggan är på finns `code` alltid:

- `available: false` + säker `reason` (t.ex. saknad/ogiltig team-repo eller base) för legacy/otillgängliga körningar.
- `available: true` med `base`, `head`, `branch` (resultBranch om inspelad), `truncated`, `diff`, `files`, `commits` (`sha`, `author`, `at`, `subject`, `merge`, `files`), `contributors` (`name`, `commits`, `files`) och `branches` (`name`, `head`, `main`, `merged`, `commits` utan per-commit-filer, `files` aggregerade från base till tip, `contributors`).

### Medvetna beslut och kvarvarande omfattning

- Diffen är `base..team-main` med committeda trädobjekt; resultatbranchen checkas aldrig ut och dess ref i målrepot läses inte. Den visas endast som metadata (`branch`) när `run.json` spelat in den.
- Replay: kodvyn är helt dold före inspelad finish. Därefter filtreras commits på `at <= position` och branches på motsvarande sätt; aggregerad diff/fillista visas först när alla toppnivå-commits ligger före vald tid. Ingen delvis diff beräknas för ett tidigare skede.
- Begränsningar: diff 256 KiB, 64 toppnivå-commits, 32 commits per branch, 24 branches, 200 filer och 80 filer per commit; överskridande sätter `truncated: true`. Branchdetaljer beräknas för base..tip och kan därför vara tomma för en branch som pekar på base.
- Endast committeda objekt läses; working tree, staged/uncommitted filer, prompts, stdout/stderr, artefakter och symlinks serveras aldrig. `--show-code` exponerar committed difftext men inga godtyckliga filer och inga skrivoperationer.
- Testtäckning i repot: Go-tester för snapshot/API, flagg-off/no-leak, symlink-/path-säkerhet, CLI-parsing och runtime-events, samt Node-replaytester för replayavskärning, contributors, DOM-säker rendering och flagg-off. Chrome smoke (flagg off = dold/ingen läcka, flagg on = renderas) är verifierad men är inte ett automatiserat test i repot; manuell smoke kan göras med `./neil dashboard --show-code <run-directory>`.


## Live code/Git-flik

Opt-in `--show-code` visas nu som en **Code & Git**-flik bredvid **Merges** i **Git & code**-panelen. Fliken uppdateras live med committade brancher, commits, filer, contributors samt bounded diffar för aktiva brancher och main; utan flaggan visas bara en opt-in-hint och ingen `code`-projektion.


## Live file changes

Med `--show-code` visas nu även en samlad **Live file changes**-logg i **Code & Git**-fliken: uncommitted filer från validerade `agents/agent-N/checkout` (spårade diffar och untracked filer), sorterade nyast först med fil, status, `+/-`, tid och bounded diff. Ingen per-agent-gruppering görs. Loggen uppdateras via SSE-strömmen `/api/events` när förändringar upptäcks medan agenterna skriver (med polling av `/api/run` som fallback om strömmen inte är tillgänglig) och filtreras av replaytiden; symlänkar, prompts, stdout/stderr och filer utanför agent-checkouts läses aldrig. Utan kodläge (`--no-show-code`) exponeras ingen `code`-projektion; `--show-code` är standard och kan anges för tydlighet.


## Liveuppdatering via SSE

Dashboarden öppnar en same-origin Server-Sent Events-ström på `/api/events`. Servern skickar en initial snapshot, sedan endast ändrade snapshots när runfiler, Git-refs eller agenternas arbetsträd ändras; aktiva runs får även lätta `observed`-tidsuppdateringar och en tyst ström får keepalive-kommentarer. Klienten faller tillbaka till polling av `/api/run` var 750:e ms om `EventSource` saknas, strömmen kopplas ner eller inte kan ansluta, och återgår automatiskt till strömmen när den öppnas igen. Samma Host-kontroll, loopback-bindning, CSP (`connect-src 'self'`), säkra felsvar och `--no-show-code`-gräns gäller för `/api/events` som för `/api/run`.

## Paneldelning i Coordination

Coordination & repository visar **Context** (board notes/claims), **Messages**, **Delivery** med flikarna **Code & Git**, **Reviews** och **Merges** (Code & Git är första och standardvy), samt **Team** med **Recruitment** (Reviewers-fliken är borttagen). I dashboarden kallas den interna team-referensen `main` för **Team branch** (och merge-händelser visar ”Merged into team branch”), så det inte förväxlas med målrepots `main`-branch. Skill/hook- och watchdog-paneler visas fortsatt bara när sådana events finns.


**Messages-panelen** har nu två flikar: **Messages** med meddelandelistan (inklusive leverans-/kvittensstatus) och **Diagram** med det sammanslagna zig-zag-diagrammet.


Standard är nu att `neil dashboard` visar kod/Git; `--no-show-code` stänger av projektionen och ger samma säkra ingen-kod-läge som tidigare.


## Turn timeline: Turns och Usage & cost

Turn timeline-panelen har nu två flikar: **Turns** (agent-lanes) och **Usage & cost** (summering, per agent och cumulative usage over time). Flikarna delar replayposition och fokusfilter, och Usage-flikens etikett visar en kompakt live-summa.
