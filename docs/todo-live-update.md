# Todo: Nová verzia Libro bez prerušenia terminálov a agentov

Stav: implementované. Rozdiely oproti návrhu:

- `libro` je sám držiak (nie odpojený proces); drží port, terminály, control endpoint a Electron. Server
  (`libro serve`) beží ako jeho dieťa na náhodnom porte a držiak mu preposiela HTTP a WebSockety;
  bežiace terminály obsluhuje priamo, takže ich spojenie výmenu prežije.
- Kód je v balíku `internal` (`holder.go`, `holder_rpc.go`, `terminals.go`), RPC je HTTP s tokenom.
- Stránky sa po výmene obnovia samy: g-sui pri novom `InstanceID` servera stránku znova načíta.
- Kópie servera (`<data>/servers/libro-<hash>`) robí držiak, nie `make install`; ponechá aktuálnu
  a predchádzajúcu.
- Kompatibilitu overuje `holderProtocol` (`libro serve --check`); nespätne kompatibilnú zmenu RPC
  alebo migráciu treba označiť jeho zvýšením. `make` navyše vloží odtlačok kódu držiaka
  (`version.Holder`); keď sa líši, reload prebehne a `make install` vyzve na `libro restart`.
- Výmena počká (najviac 2 minúty) na rozbehnuté HTTP požiadavky, napr. push alebo pull
  v Repozitároch; akcie stránky čakajú cez `backendActionMu`.
- Každá stránka terminálu má vlastnú frontu správ; pomalá stránka sa odpojí a znova pripojí,
  nezdrží proces ani ostatné stránky. Nová stránka prinúti celoobrazovkový program prekresliť sa.
- Bez výhradného zámku inštancie: vývojové inštancie vlákien (`--dev --port N`) zámerne zdieľajú
  jednu inštanciu; kópie servera má preto každý port vo vlastnom priečinku.

## Overview

Po `make install` beží stále stará verzia Libro, kým sa Libro nereštartuje. Reštart dnes zastaví
všetky terminály, agentov a projektové aplikácie (`internal/restart.go:11`).

Cieľ: po inštalácii sa načíta nový server (UI aj funkcie), ale procesy v termináloch bežia ďalej
a po výmene sú znova pripojené k panelom.

Riešenie: rozdeliť dnešný jeden proces na dva.

| Držiak (`libro hold`) | Vymeniteľný server (`libro serve`) |
|---|---|
| PTY a procesy v nich, čítanie, vstup, resize, ukončenie stromu procesov | HTTP server a UI |
| Celý dnešný `components.TerminalManager`: replay, exit kódy, agent stav, tituly, prompty, Codex detekcia | Databáza a layout |
| Managed logy child agentov vrátane redakcie tajomstiev | Projektové, agentové a thread akcie |
| Index objavených URL (`terminal_urls.go`) | Ukladanie session agenta do DB (`reportSession`) |
| Stabilný backend control endpoint pre agentov (preposiela serveru) | Ostatné funkcie Libro |
| Dohľad nad serverom, výmena, návrat na predchádzajúcu verziu | |

Electron ostáva samostatný proces. Pri výmene servera iba znovu načíta okno.

### Prečo hrubší držiak

Prvý návrh mal tenký držiak (iba PTY a surový výstup) a nový server by stav terminálov
rekonštruoval prehratím posledných 4 MB výstupu. Audit ukázal, že to nestačí: stav agenta, priorita
titulu, rozpracovaná OSC sekvencia, Codex session a `CODEX_HOME`, stav redakcie tajomstiev a súvislosť
managed logov sú v pamäti `TerminalSession` (`terminal.go:123–162`, `agent_activity.go:59–66`,
`managed_terminal.go:155–186`) a z posledných 4 MB sa spoľahlivo neobnovia.

Presun celého `TerminalManager` do držiaka zachová existujúci kód a odstráni rekonštrukciu.
Cena: zmena v termináloch alebo integrácii agentov (`internal/components/terminal*.go`,
`agent_*.go`, `managed_terminal.go`) vyžaduje úplný reštart. Hranicu sa dá neskôr zmenšiť.

### Zamietnutá alternatíva: `exec` servera s odovzdanými PTY

Server by zavolal `syscall.Exec` novej binárky a odovzdal otvorené PTY deskriptory. Menej kódu, ale:
celý stav v pamäti sa stratí rovnako ako pri tenkom držiaku, nefunguje na Windows, a pád novej verzie
hneď po `exec` zatvorí všetky PTY a ukončí všetky procesy bez možnosti návratu.

### Dnešný stav (z kódu)

- `main.go:69` spúšťa `libro.Run`. Ten otvorí HTTP server a cez `OpenDesktop`
  (`internal/desktop.go:17`) spustí Electron ako dieťa; po zatvorení Electronu server skončí
  (`internal/app.go:1667–1673`). Electron (`electron/main.js:1335`) spustí server sám, ak nebeží.
- Všetky PTY vlastní `components.TerminalManager` v serveri (`terminal.go:112`, `pty.StartWithSize`
  na riadku 294).
- Terminály vznikajú viacerými cestami: panely cez `hydrateApp` (`internal/app.go:69`), obnova cez
  `resumeBackendTerminals` (`internal/app.go:1665`), projektové aplikácie cez `StartWithEnvironment`
  (`internal/application_control.go:291`), child/QA agenti cez `StartManaged` (`internal/child_control.go:372`).
- Ukončenie: `CleanupRuntime` → `stopRuntime` → `tm.StopAll()` (`internal/app.go:615`), SIGTERM handler
  (`internal/app.go:629`) a `app.close.all` (`internal/app.go:1514–1545`), ktoré volá `stopRuntime` priamo.
- Agenti volajú Libro cez `libro mcp` alebo CLI → `agentControlCommand` (`internal/agent_control.go:25`),
  ktoré pri každom volaní číta `backend-control-<port>.json`. Pi používa rozšírenie a CLI
  (`agent_activity.go:151–189`). Bežiace `libro mcp` procesy ostávajú v starej verzii.
- Obnova layoutu neukladá porty aplikácií a vynecháva panely `project-command` a QA agentov
  (`internal/layout_restore.go:16–17, 245–253`).

## Database Changes

Žiadna nová tabuľka. Podmienky:

- Vždy iba jeden aktívny zapisovateľ: nový server štartuje až po tom, ako starý zavrie DB.
- Návrat na predchádzajúcu verziu je bezpečný iba pri spätne kompatibilných zmenách schémy a formátu
  layoutu. Migrácia, ktorá to porušuje, musí v `make install` vynútiť úplný reštart.

## Code Changes

### Backend

**Nové súbory:**

- `internal/holder/holder.go` – proces držiaka: vlastní `components.TerminalManager`, prijíma príkazy
  od servera, posiela mu udalosti. Výhradné vlastníctvo inštancie zámkom v dátovom adresári inštancie
  (podľa názvu inštancie, nie iba portu; `internal/port.go:13–44`, `internal/db.go:47–69`).
- `internal/holder/protocol.go` – RPC nad existujúcim API `TerminalManager` (`Start*`, `Stop`,
  `StopSession`, `AgentStatus`, `AgentSession`, `IsRunning`, `Logs`, `ManagedStatus`,
  `InterruptManaged`, …) a prúd udalostí (agent stav, titul, session ID, exit). Každé spustenie má
  nemenné `runID`; `StopSession` a udalosti pracujú s ním, nie s ID panela (`terminal.go:565`).
  `ProtocolVersion` a identita buildu v `hello`.
- `internal/holder/transport.go` – 127.0.0.1, 32-bajtový token v súbore 0600 v adresári 0700
  (vzor `startBackendControl`, `internal/backend_control.go:23`), limity veľkosti správ, timeouty,
  pripojený je iba jeden aktívny server. Na Windows overiť ACL súboru s tokenom.
- `internal/holder/supervise.go` – spúšťa server, riadi výmenu (nižšie), obmedzuje opakované pády.
  Cestu k inštalácii si uloží pri svojom štarte; `os.Executable()` po prepísaní binárky na Linuxe
  vracia cestu s „(deleted)“.
- `internal/holder/control.go` – trvalý backend control endpoint. Zapisuje `backend-control-<port>.json`
  raz za život držiaka a požiadavky agentov preposiela aktuálnemu serveru. Počas výmeny ich podrží,
  kým nový server nie je pripravený. Tým fungujú aj staré `libro mcp` procesy bez retry na ich strane
  a žiadna akcia sa nevykoná dvakrát.
- `internal/holder/holder_test.go` – testy protokolu (aj cez `net.Pipe`).
- `internal/holder/swap_integration_test.go` – reálny držiak a dva postupne spustené servery (tabuľka nižšie).
- `internal/reload.go` – CLI `libro reload` a control akcia `reload`.

**Upraviť:**

- `main.go:48` – príkazy `hold`, `serve`, `reload`. `libro` bez argumentov: ak držiak inštancie nebeží,
  spustí ho odpojene (na Linuxe počítať so `systemd-run --scope` z desktop súboru, `Makefile` sekcia
  Desktop integration), potom otvorí alebo zaostrí jedno Electron okno inštancie.
- `internal/components/terminal.go` – `TerminalManager` ostáva, beží v držiaku. Doplniť:
  - nepretržité čítanie PTY nezávislé od servera; pomalý alebo odpojený odberateľ sa odpojí,
    PTY sa nezastaví (dnes konečná fronta, `terminal.go:414–445`);
  - attach s jednoznačným poradím: snapshot výstupu s rozsahom offsetov, potom živý výstup, prípadné
    oznámenie chýbajúceho rozsahu, exit s konečným offsetom;
  - zachovanie logov a exit kódov skončených sessions, kým ich server nespracuje (`terminal_logs.go:32`);
  - `DetachAll` (výmena) oddelene od `StopAll` (koniec Libro).
- Terminálové WebSockety (`RegisterTerminalRoutes`, `terminal.go:905`): server ich preposiela do držiaka
  s rovnakou kontrolou `allowed` a same-origin. Držiak nie je priamo dostupný z webových stránok.
- `internal/components/agent_activity.go`, `terminal.go:281–283` – MCP konfigurácia, hooky a `LIBRO_BIN`
  používajú stabilnú cestu k CLI (`~/.local/bin/libro`), nie cestu ku konkrétnej verzii servera.
- `internal/cli_tools.go:24–94` – nová verzia nesmie zmazať pribalené nástroje, ktoré používajú živé
  terminály. Prostredie nových príkazov pripravuje vždy aktuálny server a posiela ho držiaku celé
  (príkaz, cwd, env).
- `internal/app.go`
  - `Run` (riadok 668) – obnova v poradí: inventár držiaka → obnova layoutu → priradenie živých sessions
    k panelom (vrátane projektových aplikácií, ich portov a QA agentov) → priradenie `reportSession`
    callbackov (`internal/app.go:309–333`) → sprístupnenie servera. Počítadlo ID panelov obnoviť aj
    podľa inventára (`internal/state.go:180–185`).
  - `hydrateApp` (riadok 69) a `resumeBackendTerminals` (riadok 1665) – živú session iba pripojiť,
    agenta nespúšťať znova cez `ResumeAgentCommand`.
  - Režim výmeny: prestať prijímať akcie meniace stav, dokončiť rozpracované (worktree, štart aplikácie,
    hydratácia), zastaviť background úlohy (git refresh `project_git_info.go:136–169`, agent updater
    `agent_updates.go:120–149`, GNOME watcher `terminal.go:27`), uložiť layout, `DetachAll`, zavrieť
    HTTP a DB, potvrdiť držiaku. Výmenu spúšťa správa od držiaka, nie SIGTERM.
  - SIGTERM servera (riadok 629), `app.close.all` (riadky 1514–1545) a zatvorenie okna: úplné ukončenie
    ide cez držiak; pokus o zatvorenie počas výmeny počká na jej koniec.
  - Automatická aktualizácia agentov pri štarte servera sa riadi uloženým časom poslednej kontroly,
    nie každým štartom servera.
- `internal/application_settings.go:97–143`, `internal/application_control.go:196–265` – rezervácie
  portov sa po výmene obnovia z inventára držiaka skôr, ako sa sprístupní ovládanie aplikácií, aby
  `killApplicationPort` nezabil vlastnú bežiacu aplikáciu.
- `internal/child_control.go:609–629` – `refreshChild` nesmie počas obnovy označiť bežiaceho child
  agenta ako `failed`; pokus ostáva ovládateľný cez `status`, `interrupt`, `followup`, `cleanup`.
- `internal/open_control.go:62–74`, `internal/app.go:675` – dostupnosť Electronu neodvodzovať od
  argumentu `desktop`; Electron sa pri pripojení zaregistruje.
- `internal/restart.go` – pridať `reload` (výmena servera bez zastavenia terminálov). `restart` ostáva
  pre zmenu držiaka alebo Electronu.
- `internal/desktop.go:17` – Electron spúšťa spúšťač `libro`, nie server.
- `Makefile` (`install`)
  - Binárky verziovať (`~/.local/share/libro/versions/<verzia>-<hash>/libro`), `libro` v `~/.local/bin`
    je stabilný spúšťač. Predchádzajúca funkčná verzia ostáva na disku pre návrat.
  - Na konci `libro reload`, ak Libro tejto inštalácie beží. Pomenované inštancie a `--dev`
    sa automaticky nevymieňajú.
  - Ak sa zmenili Electron súbory (`APP_FILES_CHANGED=true`), protokol držiaka alebo kód v držiaku,
    vypísať, že treba úplný reštart (`libro restart`).

### Výmena servera (supervise.go)

1. Kandidát: `libro serve --check` novej binárky overí verziu protokolu držiaka, formát runtime stavu,
   DB a verziu bežiaceho Electronu. Pri nekompatibilite starý server beží ďalej a UI ukáže výzvu
   na úplný reštart.
2. Starý server prejde režimom výmeny a potvrdí ukončenie.
3. Držiak spustí nový server a čaká na pripravenosť (`/ready` s identitou inštancie, generáciou
   servera a buildu, až po dokončenej obnove).
4. Ak nový server nie je pripravený do limitu alebo padá, držiak spustí predchádzajúcu verziu a UI
   ukáže chybu.
5. Držiak uvoľní podržané požiadavky agentov a oznámi Electronu a stránkam novú generáciu.

### Frontend

- `electron/main.js`
  - Pri výmene servera neukončovať aplikáciu; po oznámení novej generácie počkať na `/ready`
    (dnešné `waitForServer`, riadky 603–633, berie akúkoľvek HTTP odpoveď) a zavolať
    `mainWindow.webContents.reload()`.
  - `startGoServer`/`stopGoServer` (riadky 544–576) nahradiť pripojením na držiak; `quitApp` žiada
    držiak o úplné ukončenie. Jedno okno na inštanciu.
- `internal/components.go:3511–3584` – terminálový klient: pri dočasnej nedostupnosti servera skúšať
  dlhšie (dnes 4 pokusy ≈ 1 s) a rozlišovať výmenu od skončenia terminálu. Pri pokračovaní buď
  pokračovať od známeho offsetu, alebo vyčistiť xterm pred replay, aby sa história nezdvojila.
- Obnova obrazovky TUI: po pripojení vynútiť prekreslenie aj bez zmeny rozmerov (`claimSizeLocked`,
  `terminal.go:749–760`, dnes pri rovnakých rozmeroch nevolá `Setsize`); odpovede xterm na historický
  replay neposielať do procesu. Zachovať pravidlá vlastníctva rozmerov medzi telefónom a desktopom.
- Snapshot stavu (agent stav, titul) oddeliť od živých udalostí: snapshot nesmie spúšťať zvuk dokončenia
  (`workspace.js:1102–1110`) ani ukladanie názvu vlákna (`components.go:3587–3596`).
- `internal/workspace.js` – pri výmene krátky stav „Načítava sa nová verzia“ a obnovenie stránky aj
  mimo Electronu.
- `internal/phone.js`, `internal/phone.go:59–65` – obnovenie pri zmene generácie servera aj bez udalosti
  `online`; URL uchová vlákno aj panel.

## Obmedzenia

- Prvá inštalácia s držiakom vyžaduje úplný reštart; až ďalšie kompatibilné verzie sa vymenia živo.
- Zmena v držiaku (terminály, integrácia agentov, managed logy), v protokole alebo v `electron/*.js`
  vyžaduje úplný reštart.
- Browser panely (webview) sa pri obnovení okna znovu načítajú. Prihlásenia ostanú, neuložený stav
  stránky sa stratí.
- Bežiaci agenti majú starý `libro mcp`; nové MCP nástroje uvidia až po novom spustení agenta.
  Formát control požiadaviek musí ostať spätne kompatibilný.
- Výpadok UI počas výmeny: cieľ 1–3 s, nie záruka. Procesy v termináloch bežia ďalej.
- Pád držiaka nemusí ukončiť všetky potomstvá procesov (`process_unix.go:40–67`); držiak preto musí byť
  malý a stabilný.

## Implementation Steps

1. Oddeliť správu terminálov od servera za rozhranie s dnešným API `TerminalManager`; server ho zatiaľ
   volá v tom istom procese. Bez zmeny správania.
2. Balík `internal/holder`: proces, `runID`, protokol, transport, neblokujúci výstup, attach s offsetmi.
   Závislosť: 1.
3. Server sa pripája na držiak (zatiaľ bez výmeny). Terminálové WebSockety cez server do držiaka.
   Závislosť: 2.
4. Obnova po štarte servera: layout, živé sessions, projektové aplikácie a porty, QA agenti, callbacky.
   Závislosť: 3.
5. Režim výmeny a úplné ukončenie vo všetkých cestách (SIGTERM, `app.close.all`, okno, CLI, headless).
   Závislosť: 3.
6. Trvalý control endpoint v držiaku a `/ready` servera. Závislosť: 5.
7. Ručná výmena (`libro reload`) s aktívnymi terminálmi, agentmi a aplikáciami. Závislosť: 4, 5, 6.
8. Electron, prehliadač a telefón: obnova po výmene, terminálový reconnect, TUI prekreslenie, snapshot
   bez vedľajších účinkov. Závislosť: 7.
9. Verziované binárky, kontrola kandidáta, návrat na predchádzajúcu verziu. Závislosť: 7.
10. `make install` volá `libro reload`, hlásenie o úplnom reštarte. Závislosť: 9.
11. `make check`, integračné testy, ručná skúška na Linuxe, macOS a Windows.

Automatickú výmenu v `make install` zapnúť až po overení spoľahlivej ručnej výmeny.

## Testy

| Oblasť | Test |
|---|---|
| Procesy | Rovnaké PID terminálu, agenta a aplikácie pred výmenou a po nej. |
| Výstup | Výstup bez pripojeného servera vrátane pretečenia bufferu; agent sa nezastaví. |
| Ukončenie | Proces skončí počas výmeny; exit kód a log ostanú. |
| Súbeh | Súčasný attach, stop, štart a `reload`. |
| Aplikácie | Shared aj per-thread aplikácia zachová port, `status`, `logs`, `stop`. |
| Child agenti | Zachovaný pokus, stav, log; funguje `interrupt`. |
| Redakcia | Tajomstvo rozdelené cez hranicu výmeny sa v logu redaguje. |
| Codex | `/new`, bežiaci subagenti, ukončený Codex so živým shellom. |
| MCP | Ten istý dlhobežiaci `libro mcp` volá pred výmenou, počas nej a po nej; žiadna akcia dvakrát. |
| Frontend | Desktop a telefón na rovnakom termináli; bez zdvojenej histórie. |
| TUI | Obnova obrazovky bez zmeny rozmerov. |
| Inštancie | Predvolená, pomenovaná a `--dev` sa navzájom neovplyvnia. |
| Návrat | Nekompatibilný protokol, chybná binárka, neúspešná obnova servera. |
| Ukončenie Libro | Zatvorenie počas výmeny, pád Electronu. |

## Ručná skúška

1. Spustiť Libro, otvoriť terminál s `top`, agentov Claude, Codex a Pi, projektovú aplikáciu,
   QA child agenta a browser panel; otvoriť stránku na telefóne.
2. Zmeniť viditeľný text v UI, `make install`.
3. Overiť: okno aj telefón sa obnovia s novým textom; `top` beží; agenti pokračujú a ich stav sedí;
   aplikácia beží a `libro application logs` má súvislý výstup; MCP volanie agenta počas výmeny prejde.
4. Zmeniť `electron/main.js`, `make install` → hlásenie o potrebe úplného reštartu.
5. Nainštalovať binárku, ktorá pri štarte padne → návrat na predchádzajúcu verziu, terminály bežia.
6. Zatvoriť Libro → všetky procesy aj držiak skončia.
