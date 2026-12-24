# Del 4 – Adaptiv teamstorlek och duplicate claims

## Syfte

Självrekrytering ska vara effektiv utan att teamet växer med dubbelarbete.

## Leverabler

- Normalisera claim- och rekryteringstexter.
- Upptäck nära dubbletter mot aktiva claims och köade rekryteringar.
- Avvisa överlappande `neil recruit` med tydlig anledning.
- Föreslå retire för en agent som saknar unikt arbete.
- Visa ledig kapacitet, dubbletter och rekommendation i `neil recruit --status`.

## Beroenden

- Del 1: events och skillruntime.

## Acceptanskriterier

- Dubbletter stoppas med förklaring, utan att blockera annat arbete.
- Jämlika agenter, claim-TTL och befintlig concurrent-limit bevaras.
- En agent som redan arbetar med ett område blir inte avstängd av misstag.

## Test

- Enhetstester för normalisering och likhetsdetektion.
- Integrationstest med två agenter som försöker claima samma område.
- Test att olika områden med liknande ord inte felaktigt klassas som dubblett.

## Uppföljning: rekryteringskommandots hjälpflaggor

I körningen för del 3 tolkades `neil recruit --help` som en uppgift och startade en extra agent. `neil recruit --help` och `neil recruit -h` ska visa hjälp utan att köa en rekrytering. Okända flaggor ska ge ett tydligt fel i stället för att tolkas som uppgifter. Lägg till CLI-tester som verifierar att inget av fallen skriver en rekryteringsbegäran och att `--status` fortsätter fungera.

## Uppföljning: kan vi förklara och utvärdera teamstorleken?

Del 3 startade med två agenter och ett tak på tio. Två rekryteringar gav totalt fyra agenter, men en av dem utlöstes av `--help`. Fyra var alltså ett utfall, inte ett dokumenterat beslut om optimal teamstorlek.

- Följ om det fanns konkret, obemannat arbete som kunde startas direkt när teamet hade ledig kapacitet. Skilj det från arbete som väntade på ett gränssnitt, riskerade filkonflikter eller redan hade en ansvarig.
- Gör det möjligt att i efterhand se varför en rekrytering gjordes eller varför teamet inte växte trots ledig kapacitet, utan att införa ett fast måltal för antal agenter.
- Jämför upprepade körningar av samma uppgift med olika tak, exempelvis 4 och 7, med samma startteam, modell och acceptanstester. Mät väggtid, tokens/kostnad, väntetid för review och omarbete; räkna inte ett högre agentantal som en vinst i sig.

## Separat uppföljning: överflödiga auto-reviewers

I körning `neil-1582029466` auto-rekryterades agent 5–8 för R1–R4. Agent 5 och 6 lämnade en review var trots att en annan agent redan hade godkänt samma head; agent 6 hittade ett konkret problem. För R3 och R4 hann andra agenter godkänna och merga innan den dedikerade reviewern avslutade sin tur utan egen review. Tidslinjen gjorde inte den skillnaden tydlig.

- Undersök när Neil bör ge befintliga agenter företräde, och kontrollera att uppdraget fortfarande är relevant innan en dedikerad reviewer startar. Utvärdera om pågående granskning av ett redan mergat eller ersatt head kan avslutas utan att förlora värdefull extra granskning av en ännu öppen ändring.
- Gör det synligt i dashboarden att agenten är en dedikerad reviewer, vilken request den fick, och om den lämnade en review eller om uppdraget redan var löst när turen avslutades.
- Täck kapplöpningen med ett schemaläggartest: en befintlig agent granskar medan en dedikerad reviewer köas eller arbetar. Mät onödiga turer och kostnad utan att sänka reviewkvaliteten.

### Åtgärdat efter del 7-körningen: auto-reviewers som ändå startade och hoppade över

I del 7-körningen (`neil-2655256854`) blev agent-5, 7, 8 och 9 dedikerade auto-reviewers för R1–R4, men alla fyra slutade som `skipped (resolved)`. En annan agent hade redan godkänt samma head innan reviewern blev klar:

- R1: agent-2 godkände 21:05:15; reviewern agent-5 avslutade 21:08:23.
- R2: agent-1 godkände 21:04:55; reviewern agent-7 avslutade 21:08:31.
- R3: agent-3 godkände 21:11:03; reviewern agent-8 avslutade 21:13:06.
- R4: agent-2 godkände 21:11:58; reviewern agent-9 avslutade 21:13:04.

Det betyder att dedikerade reviewers fortfarande rekryteras och får en tur när vanliga agenter redan är på väg att granska, och att de sedan avslutar med en tom/skippad granskning. Det bör undersökas och förbättras:

- Vänta längre med auto-reviewer-fallbacken när aktiva agenter redan har en review på gång, så att en dedikerad reviewer inte startas i onödan.
- Om en review-request får ett beslut för samma head medan en dedikerad reviewer väntar eller kör, bör reviewern stoppas/skippas tidigare och helst inte behöva fullfölja en tur för att upptäcka att arbetet är löst.
- Dashboarden ska inte visa `Working on: Reviewing R1` för en reviewer som är retired/skipped; visa i stället det faktiska utfallet eller utelämna arbetsraden. Sammanfattningen `Reviewer R1: Skipped (resolved)` är korrekt, men arbetsraden blir motsägelsefull.
- Lägg till ett integrationstest för hela förloppet: review-request → annan agent godkänner → dedikerad reviewer ska inte lämna dubbelgranskning, och dashboarden ska visa rätt utfall.

**Genomfört:** dedikerad fallback rekryteras nu först när ingen annan aktiv vanlig agent finns; en pågående dedikerad reviewer avbryts när assignmenten blir resolved/superseded; dashboarden utelämnar den missvisande `Working on`-raden för retired/skippade reviewers. Tester täcker busy-peer-prioritering och avbrott mitt i reviewerns tur.

## Plan för senare: ökad arbetsdelning mellan agenter

Del 4-körningen (`neil-1912112521`) och auto-reviewer-körningen visade att två agenter ofta delar arbetet i två spår och sedan inte rekryterar fler, trots ledig `maxAgents`-kapacitet. Det behöver inte vara fel, men vi vill kunna förstå och förbättra när arbetet faktiskt kan delas i fler oberoende enheter.

### 1. Skärp prompten och beslutsloggen

- Låt varje agent först skriva en **work inventory** på boarden: möjliga delar, berörda filer/moduler, beroenden och vad som kan göras parallellt.
- Kräv att en agent som inte rekryterar uttryckligen motiverar varför, till exempel "inga oberoende enheter kvar; allt annat blockerar på X".
- Förtydliga att mindre oberoende spår kan delegeras: tester för en separat modul, dokumentation, migrationssteg, undersökning av en bugg eller review av en annan branch.
- Låt agenterna omvärdera efter varje avslutad enhet, inte bara på första turen, så att nya parallella spår upptäcks när koden har kartlagts.

**Genomfört:** boarden har note-typen `INVENTORY` (max 300 tecken). Standardprompten kräver att varje agent publicerar en work inventory med oberoende enheter, filer/moduler, beroenden och parallellt arbete innan den claimar eller rekryterar, motiverar varför den inte rekryterar om kapacitet finns, uppdaterar inventeringen efter varje avslutad enhet/merge och använder `neil work list` för att plocka nästa oberoende enhet. Semantisk claim-kontroll är medvetet inte inbyggd (se avsnitt 4) och mätprotokollet finns i avsnitt 3.

### 2. Strukturera arbetet på boarden

- Inför en enkel work item-modell med id, område/filer, beroenden, ägare och status.
- Låt `neil recruit --status` visa obemannade arbetsenheter och vilka som är blockerade av andra.
- Låt en ledig agent plocka nästa oberoende enhet direkt och upptäck överlapp mot faktiska filer/moduler, inte bara mot liknande fritext.
- Behåll principen att agenterna äger uppdelningen; Neil ska inte hitta på en central plan.

**Genomfört:** strukturerade work items lagras i `shared/work-items.jsonl` med id (`W1…`), titel, filer/områden, beroenden, ägare och status. `neil work add "<title>" --files a,b [--depends W1]`, `neil work list`, `neil work claim W1` och `neil work done W1` används av agenterna; claims kräver att beroenden är klara och avvisar överlappande fil-/områdesanspråk mot en annan ägares pågående arbete. `neil recruit --status` visar dessutom arbetsenheter, aktiva claims och senaste work inventory per aktiv agent. Kvar är semantisk claim-kontroll och mätningarna.

### 3. Mät nyttan innan fler agenter blir standard

- Jämför samma uppgift med olika teamstorlek och samma modell/checks.
- Mät väggtid, väntetid på review, tokens/kostnad, konflikter/omarbete och antal onödiga reviews.
- Skilj på arbete som var genuint oberoende och arbete som bara såg parallellt ut men blockerades av gränssnitt eller filer.

**Mätprotokoll (dokumenterat):** kör samma repo, uppgift, modell och checks med `maxAgents` 4 respektive 7 (minst två körningar per tak). Data finns i `run.json` (tid, turer, `usageSummary`), `shared/events.jsonl` (turn/review/recruit/merge/retire-händelser), `shared/work-items.jsonl` (skapad/claimad/klar-tid och beroenden) och `shared/reviewer-outcomes.jsonl` (submitted/skipped). Beräkna väggtid från start till finish, tokens/kostnad från usage, reviewväntan mellan `review.requested` och första `review.responded`/merge, beroendeväntan från `createdAt` till `claimedAt` (eller beroendets `doneAt`), dubbelgranskning som antal review-svar eller reviewer-outcomes per head, och omarbete som extra merges/konflikter eller upprepade claims. Inga fasta måltal för antal agenter införs; fler agenter ska bara väljas när tid/kvalitet motiverar kostnaden.

### 4. Inspiration från Agensh att utvärdera

Agensh löser delvis samma problem med en fast worker-pool och en återkommande claim-/issue-loop. Deras principer är värda att jämföra med Neils rekryteringsmodell innan vi bygger vidare:

- **Dela prompten i generisk roll och uppgiftsspecifika delar.** Agensh har en gemensam samarbetsroll (lika agenter, board, meddelanden, Git/PR) och injicerar uppgiftens brief, krav, arbetscykel och leveransregler som separata delar; skills kan lägga till egna briefs. Neils nuvarande prompt är en stor text – överväg samma uppdelning så varje uppgift kan beskriva sin egen nedbrytningsloop.
- **Gör arbetscykeln explicit och repeterad.** Agensh workers läser uppgiften/boarden/main, publicerar en `CLAIM`, implementerar, verifierar, pushar/öppnar PR och mergers, publicerar `PATCH_SUMMARY` och börjar om. En motsvarande tydlig loop i Neils prompt kan göra att agenter fortsätter leta nästa oberoende enhet i stället för att stanna efter första spåret.
- **Låt claims referera till konkreta arbetsenheter.** I Agenshs projektexempel är Gitea issues backloggen: en worker öppnar ett issue om området saknas, claimar det som `#<n>`, och claims synkas till issue-assignees. För Neil kan det motsvara work items på boarden med id, filer/område, beroenden och status, så att `recruit --status` kan visa obemannade enheter i stället för bara fritext.
- **Semantisk claim-kontroll.** Agenshs valfria `adaptive_n_agent` låter en one-shot checker-agent jämföra en ny claim mot tidigare accepterade claims med verdict `none`/`marginal`/`large`/`complete`; vid stor överlapp avslutas den nya workern utan ersättare, medan den gamla claimen fortsätter gälla även om dess författare lämnat. Neil har i dag textlikhet; en opt-in semantisk kontroll kan komplettera den, men får inte stoppa legitima kompletterande undersökningar. **Beslut:** ingen inbyggd modellbaserad checker byggs i denna omgång; deterministiska work-item-filer/beroenden, filöverlappskontroll och duplicate-claim-regler används i stället, och en extern opt-in hook/skill kan läggas till senare utan att ändra kärnan.
- **Skilj på teamstorlek och arbetsfördelning.** Agensh väljer workerantal i körningskonfigurationen och håller alla sysselsatta med en ständigt tillgänglig backlogg/claim-loop; `adaptive_n_agent` kan krympa teamet men rekryterar inte fler. Neil rekryterar i stället på begäran. Utvärdera båda modellerna: fast team med arbetskö kan vara enklare för stora uppgifter, medan Neils dynamiska rekrytering kan vara bättre när arbetet växer under körningen.
- **Idle- och koordinationssignaler.** Agensh skickar direkta meddelanden och board-inlägg mitt i en pågående tur för snabba kollisioner, och en idle watchdog påminner worker om att läsa om kraven och leta gap i `main`. Se om Neils wake-, meddelande- och liveness-signaler kan återanvändas för samma syfte.

### 5. Rekryterade agenter ska inte bli beroende av rekryterarens långa tur

I del 7-körningen (`neil-2655256854`) skapade agent-2 claims för flera arbetsströmmar och rekryterade sedan agent-3 och agent-4 med texter som ”Claim G5/G6 already owned”. De nya agenterna arbetade alltså under agent-2:s claims utan att äga dem själva. Agent-3 fick vänta på ett kontraktsvar från agent-2 medan agent-2 var mitt i en lång första tur; agent-4 blev beroende av att agent-2:s core och agent-1:s R1 först mergades. En vanlig rekryterad granskare (agent-6) granskade dessutom R1 parallellt med att agent-2 redan godkänt samma head.

Plan för att undvika detta:

- **Gör rekryteringsuppdraget självständigt.** En `neil recruit` ska innehålla en komplett uppgift med fil-/områdesgränser, förväntat resultat och acceptanskriterier så att den nya agenten inte behöver fråga rekryteraren mitt i en pågående tur.
- **Låt utföraren äga claimen.** När en rekrytering accepteras bör arbetet kopplas till den nya agentens identitet, eller den nya agenten skapa en egen claim direkt. Rekryterarens gamla claim ska inte stå kvar som ägare till arbete någon annan utför.
- **Minska beroenden i uppdelningen.** Rekrytera helst avgränsade delar som kan påbörjas och verifieras utan att vänta på att rekryterarens egen branch blir klar. Om en del är beroende av en annan ska beroendet stå i arbetsenheten och synas i `recruit --status`.
- **Undvik dubbelgranskning även för vanliga rekryterade granskare.** En review-förfrågan som redan fått beslut för samma head ska inte skicka en ny agent på samma granskning; kontrollera senaste review innan en granskare startar.
- **Mät väntetid och beroenden.** Följ hur länge rekryterade agenter väntar på svar från en upptagen rekryterare, hur ofta rekryterarens claim står kvar efter delegering, och hur mycket dubbelgranskning som sker.

**Genomfört:** Neils prompt säger nu uttryckligen att agenten bara ska claima arbete den gör själv, inte arbete den delegerar, och att en rekrytering ska vara självständig med område/filer, förväntat resultat och verifiering. En rekryterad agent får instruktionen att själv publicera sin claim för det delegerade uppdraget och inte vänta på rekryteraren om den inte är blockerad. Prompten säger också att en granskare ska kontrollera att review-requesten fortfarande är öppen för exakt head innan den börjar och inte dubbelgranska ett redan avgjort ärende. Work items lagrar `createdAt`/`claimedAt`/`doneAt` så beroende- och väntetider kan följas enligt mätprotokollet i avsnitt 3.
