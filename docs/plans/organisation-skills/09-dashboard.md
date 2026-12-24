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
