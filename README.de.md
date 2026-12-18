# lens-dump

*[English version](README.md)* · [www.vonjunge.dev](https://www.vonjunge.dev)

> **Haftungsausschluss:** Dieses Projekt steht in keiner Verbindung zu HP Inc., Poly oder deren Tochtergesellschaften und wird von diesen weder unterstützt noch gebilligt. Es ist ein unabhängiges, inoffizielles Beispiel, das die Nutzung der HP Poly Lens API anhand eines konkreten Anwendungsfalls (GraphQL API Access) veranschaulicht.

Ein Werkzeug, das die Datensätze eines Poly-Lens-Tenants über GraphQL nur liest und im Browser zeigt, welche Datensätze voneinander abhängen. Es schreibt nie in den Tenant: Jede Anfrage läuft durch eine einzige Funktion, die alles außer einer reinen `query` ablehnt. **Benutzer werden nie gelesen** (siehe *Erster Lauf*).

Es ist eine einzige ausführbare Datei pro Plattform. Sie lädt den Tenant, stellt die Seite dann nur auf `127.0.0.1` bereit, hinter einem zufälligen Token in der URL, der bei jedem Start neu erzeugt wird, und öffnet sie im Standardbrowser. Die Seite lädt nichts aus dem Netz.

## Bauen

Go 1.27 oder neuer. Mehr braucht es nicht: Die Windows- und macOS-Programme werden unter Linux mitgebaut (Cross-Compiling).

    ./build.sh      # → dist/lens-dump-windows-amd64.exe, dist/lens-dump-linux-amd64, dist/lens-dump-darwin-arm64

`build.sh` nimmt das, was in `GO=` steht, sonst `go` aus dem `PATH`, sonst `~/.local/go/bin/go`. Als Version (`lens-dump --version`) trägt es `VERSION=` ein, wenn gesetzt, sonst
`git describe --tags --always --dirty`. `dist/` ist in `.gitignore` eingetragen.

**Releases:** Ein gepushter Tag, der mit `v` beginnt (`git tag v1.0.0 && git push origin v1.0.0`), startet
`.forgejo/workflows/release.yml` auf der Forgejo-Instanz: Es lässt die Tests laufen, baut die drei Programme und
veröffentlicht sie mit einer `SHA256SUMS`-Datei als Release dieses Tags; `--version` gibt dann den Tag aus. Dafür braucht es einen Forgejo-Actions-Runner;
der Workflow verlangt das Label `docker`. Push den Tag, statt das Release vorher in der Weboberfläche anzulegen: Der
Workflow legt das Release selbst an und ersetzt eins, das es zu dem Tag schon gibt, samt Notizen und Dateien. Einen
fehlgeschlagenen Lauf kannst du also einfach neu starten.

## Zugangsdaten

Es gibt keine Konfigurationsdatei. Ein Live-Lauf fragt bei jedem Start im Konsolenfenster nach drei Werten:

    Tenant ID: …
    Client ID: …
    Client secret:        (die Eingabe wird nicht angezeigt)

Einfügen funktioniert (Rechtsklick oder Strg+V in der Windows-Konsole). Die Werte liegen nur im Arbeitsspeicher: Sie werden nie in eine Datei geschrieben, nie auf der Seite angezeigt, sind nie Teil eines Exports und sind weg, sobald das Programm endet. Wer eine Snapshot-Datei öffnet, wird nicht nach Zugangsdaten gefragt. Ein falscher Wert scheitert beim Token-Austausch (`token exchange failed: HTTP 401 …`); dann einfach neu starten. Eingaben, die per Pipe statt über eine Konsole kommen, werden Zeile für Zeile gelesen: `yes` für den Haftungsausschluss (siehe *Starten*), dann die drei Werte in derselben Reihenfolge.

**Git Bash (mintty) und Ausführungsfenster von IDEs sind keine Konsolen:** Dort ist das Secret beim Tippen sichtbar, und das Programm weist vor der Abfrage darauf hin. Starte die exe per Doppelklick, aus cmd oder PowerShell, oder in Git Bash mit `winpty lens-dump-windows-amd64.exe`.

Token- und GraphQL-Adresse sind fest eingebaut. Die Region liest das Programm aus dem Tenant selbst (`tenant.region.id`) und gibt sie an `deviceSearch` weiter, dessen eigener Standard `US-1` ist: Ohne sie liest ein `EU-1`-Tenant 0 Geräte, ohne Fehlermeldung.

## Starten

`lens-dump-windows-amd64.exe` doppelklicken (oder das Programm im Terminal starten). Ein Konsolenfenster zeigt den Haftungsausschluss und fragt, ob du einverstanden bist, fragt dann nach den Zugangsdaten und zeigt den Ladefortschritt, danach öffnet sich die Seite im Browser. Zum Beenden das Konsolenfenster schließen (oder Strg+C drücken). Schlägt etwas fehl, zeigt die Konsole den Grund und wartet vor dem Schließen auf Enter. Scheitert ein Live-Abruf,
oder musste er ein Gerät auslassen (siehe *Proxy*, *Geräte, die die API verweigert*), schreibt das Programm zusätzlich
`lens-dump-error.log` neben sich: eine Zeile pro API-Anfrage mit Uhrzeit, Schritt und Seitengröße, HTTP-Status, Dauer,
den Kosten-Headern der API (oder `missing`) und den Fehlermeldungen, Codes und Feldpfaden der API. Nach einem
`Authorization failed` fragt es die API außerdem, was vom Kostenguthaben übrig ist (`calculateQueryCost`), und schreibt
die Antwort mit ins Log. Das Log enthält keine Zugangsdaten, Tokens oder Tenant-ID und von den Datensätzen nur die IDs
der Geräte, die die API verweigert hat. Es enthält aber die Fehlermeldungen der API im Wortlaut: Die bisher gesehenen
nennen keinen Datensatz, wirf trotzdem einen Blick hinein, bevor du das Log an jemanden schickst, der bei der
Ursachensuche hilft.

**Haftungsausschluss:** Jeder Start zeigt den Haftungsausschluss von oben auf Deutsch und Englisch und geht erst nach `yes` (oder `y`, `ja`, `j`) weiter, auch beim Öffnen einer Snapshot-Datei. Bei `no` (oder `n`, `nein`) oder ganz ohne Eingabe endet das Programm, bevor es etwas öffnet, lädt oder bereitstellt. Die Antwort wird nicht gespeichert. `--help` und `--version` fragen nicht.

Das Programm ist nicht signiert, daher kann Windows SmartScreen beim ersten Mal warnen: **Weitere Informationen → Trotzdem ausführen**.

    lens-dump                                       # nach Zugangsdaten fragen, laden, Seite öffnen
    lens-dump --save-snapshot acme.snapshot.json    # laden, Rohdaten speichern, dann ansehen
    lens-dump --snapshot acme.snapshot.json         # gespeicherten Snapshot ansehen: keine Zugangsdaten, kein Netz

| Option | Bedeutung |
|--------|-----------|
| `--snapshot DATEI` | einen gespeicherten Snapshot laden statt neu zu laden. Die oberste Zeile der Seite nennt den Tenant, aus dem der Snapshot stammt |
| `--save-snapshot DATEI` | die geladenen Rohdaten als JSON schreiben, nur für dich lesbar (geht auch zusammen mit `--snapshot`, um einen zu kopieren). Die Haken werden ab dann darin gespeichert |
| `--allow-count-mismatch` | siehe *Erster Lauf*: bei abweichender Geräteanzahl weitermachen und Geräte als unvollständig markieren |
| `--insecure` | TLS-Zertifikate nicht prüfen, für ein Netz, das TLS aufbricht; siehe *Proxy* |
| `--no-browser` | keinen Browser öffnen, nur die URL ausgeben (für eine Remote-Shell oder wenn das Öffnen nicht klappt) |
| `--migration DATEI` | wo die Migrationshaken gespeichert werden; siehe *Datensätze für eine Migration markieren* |
| `--version` | die Version (den Release-Tag) ausgeben und beenden |
| `DATEI` (ohne Option) | dasselbe wie `--snapshot DATEI`: unter Windows eine Snapshot-Datei auf die exe ziehen, um sie zu öffnen |

Die URL wird immer ausgegeben. Sie ist nur vom eigenen Rechner aus erreichbar und nur mit dem Token darin. Auf einem Linux- oder macOS-Rechner, auf dem gleichzeitig andere angemeldet sind, können diese die URL samt Token aus der Befehlszeile des Browsers lesen (`ps`) und die Seite ebenfalls öffnen: Starte das Programm auf deinem eigenen Rechner.

Der Baum gliedert Geräte nach Familie, dann Modell. Policies gliedert er danach, wo sie zugewiesen sind, dann nach der Gerätefamilie (`policyFamilyId`) und dem Modell (`deviceModel`), für die sie gelten:

| Gruppe | `policyDeploymentScope` |
|--------|-------------------------|
| TENANT | `GLOBAL`, `DEVICE_MODEL`, `FAMILY_MODEL` |
| DEVICE GROUP | `GROUP`, `FAMILY_GROUP` |
| SITE | `SITE`, `FAMILY_SITE` |
| DEVICE USER GROUP | keiner: Diese kommen aus `userGroupsForTenant.policies` (`type: user_group`), siehe unten |
| INDIVIDUAL DEVICE | `DEVICE` |

Jeder andere Scope erscheint unter seinem eigenen Namen, nach diesen Gruppen. Die Policies einer Benutzergruppe liefert
`getPolicies` nicht; sie kommen mit der Benutzergruppe und haben nur `id`, `name`, `type` und `priority` (live geprüft
am 2026-12-13; `getPolicyById` hätte mehr, verweigert aber einem API-Client den Zugriff). Ihr Modell wird aus dem Namen
gelesen: das längste Modell des Tenants, mit dem der Name beginnt ("BT700 Device User Group(usr_grp2) Update Policy" →
BT700). Eine umbenannte, oder eine für ein Modell, das kein Gerät und keine Policy des Tenants hat, landet unter
"(any model)".

Eine Policy, die keine Familie nennt, bekommt sie von ihrem Gerät, sonst von den Geräten ihres Modells im Tenant; "(family unknown)" heißt, dass kein Gerät dieses Modells im Tenant ist. "(any family)" und "(any model)" enthalten die Policies, die keins von beiden nennen, etwa eine Familien-Policy (jedes Modell der Familie). Unbekanntes steht am Ende.

Auf der Seite: Einen Datensatz anklicken (im Baum oder in einer der beiden Listen rechts), um ihn auszuwählen. Dann sind im Baum die Datensätze markiert, die er **braucht** (`▲`), und die, die **ihn brauchen** (`▼` direkt, `▽` indirekt). "used by" zeigt die direkten Datensätze, für den Rest gibt es den Link "… N more (expand)". `/` springt in den Namensfilter, Esc leert ihn. Für neue Daten das Programm schließen und neu starten.

## Datensätze für eine Migration markieren

Jeder Datensatz im Baum hat ein Kästchen. Hake die Datensätze ab, die bei einer späteren Migration mitsollen. Alles,
wovon ein abgehakter Datensatz abhängt, wird ebenfalls abgehakt, ausgegraut, und lässt sich nicht abwählen, solange
dieser Haken gesetzt ist:

- alles, was er **braucht**, bis ganz nach unten: Ein Gerät bringt seinen Standort, Raum, seine Tags,
  Gerätegruppen und das Gerät mit, in dem es steckt;
- jede **Policy, die gilt** für ihn oder für einen dieser Datensätze: die eigenen Policies des Geräts, seine Modell- und
  Familien-Policies, die Policies seines Standorts und seiner Gerätegruppen, und die `GLOBAL`-Policies dafür. Von
  diesen bringt ein Gerät nur die für sein Modell oder seine Familie (`policyFamilyId`) mit,
  oder solche ohne beides: Ein TC10 bringt nicht die Studio-X52-Einstellungen des Standorts mit, den es mit ihr teilt.
  Ein abgehakter Standort, eine abgehakte Geräte- oder Benutzergruppe bringt alle ihre Policies mit. Ein Gerät soll sich nach einer Migration
  genauso verhalten wie vorher;
- **nicht die Policies von Benutzergruppen:** Welches Gerät zu welcher Benutzergruppe gehört, hängt an seinem Benutzer,
  und Benutzer werden nicht gelesen. Hake die Benutzergruppe oder ihre Policies (*DEVICE USER GROUP*) selbst ab;
- jede **Ressourcendatei**, die diese Policies verwenden (ein Hintergrundbild, eine Konfigurationsdatei): Wie eine
  Policy mit einer Datei verknüpft wird, steht unter *Erster Lauf*.

Eine Policy bringt nur die Ressourcendateien mit, die sie verwendet: Wer eine Policy abhakt, bekommt diese Policy und
ihre Dateien, und eine Familien-Policy, die
über eine Studio X52 hereinkommt, zieht nicht jede andere X52 mit. Was einen Datensatz nur *benutzt*, kommt nicht mit:
Wer einen Standort abhakt, hakt damit nicht dessen Räume oder Geräte ab, und wer eine Ressourcendatei abhakt, bekommt
nur diese Datei. Ein Datensatz, dessen ID lens-dump selbst
bilden musste (`[id synthesised]`), lässt sich nicht selbst abhaken: Ein späterer Snapshot kann diese ID einem anderen
Datensatz geben; mitgenommen wird er trotzdem, wenn ein abgehakter Datensatz ihn braucht. Policies lassen sich nie als vollständig
nachweisen (siehe *Erster Lauf*), daher steht über dem Baum "may be incomplete", sobald die Liste ein Gerät, einen
Standort oder eine Gerätegruppe enthält. Mit der Maus über einem ausgegrauten Kästchen, oder nach Auswahl des
Datensatzes, steht, warum er dabei ist ("needed by …", "applies to …").

Jede Gruppe im Baum (ein Typ, eine Gerätefamilie oder ein Modell, eine Policy-Gruppe, -Familie oder -Modell) hat ebenfalls ein Kästchen: Es hakt alles darunter ab,
was noch nicht dabei ist, oder, wenn alles dabei ist, nimmt es die Haken darunter wieder heraus (Datensätze, die ein
anderer Haken mitzieht, bleiben). Es ist halb abgehakt, wenn nur ein Teil der Gruppe dabei ist, und die Gruppe zeigt,
wie viele ihrer Datensätze in der Migration sind ("· 3 in migration"). Solange ein Filter eingegeben ist, wirkt ein
Gruppenkästchen auf die angezeigten Datensätze. **Untick all** (über dem Baum) leert die Liste nach einer Rückfrage.

**Wo die Haken gespeichert werden** (bei jedem Klick gespeichert, beim Start gelesen):

1. `--migration DATEI`, falls angegeben;
2. sonst, wenn ein Snapshot mit `--save-snapshot` gespeichert wird, **diese neue Datei** ("Speichern unter": Eine Kopie
   behält die Haken, mit denen sie kopiert wurde, ein Live-Lauf übernimmt die Haken aus `migration.json`), sodass sie
   beim erneuten Öffnen da sind;
3. sonst, wenn eine Snapshot-Datei geöffnet wurde, **genau diese Datei** (sie bekommt einen Abschnitt `migration`);
4. sonst `migration.json` neben der exe.

Eine Hakendatei (oder der Abschnitt `migration` eines Snapshots), die sich nicht lesen lässt oder zu einem anderen
Tenant gehört, wird weder geladen noch überschrieben: Die Seite sagt, warum, die Kästchen sind gesperrt, und das
Durchsehen funktioniert wie gewohnt. **Export** liefert dann eine Kopie ohne Haken. Ein abgehakter Datensatz, der
nicht mehr in den Daten ist, bleibt in der Liste und wird als fehlend gekennzeichnet.

**Weitergeben:** **Export** (über dem Baum) lädt die aktuellen Daten samt Haken als eine Datei herunter,
`<tenant>-<datum>.snapshot.json`. Schick sie jemandem; diese Person zieht sie auf ihre exe (keine Zugangsdaten, kein
Netz) und sieht dieselben Haken. Ihre Änderungen werden in diese Datei zurückgespeichert, sie kann sie also
zurückschicken. Die Datei enthält das gesamte Inventar des Tenants, also nur dorthin schicken, wo das Inventar hin darf.
Ein Snapshot ohne Haken hat keinen Abschnitt `migration`, dasselbe Format wie ältere Snapshots.

## Proxy

Das Programm nutzt den Proxy aus `HTTPS_PROXY` / `HTTP_PROXY` (und `NO_PROXY`), falls gesetzt. Sonst nutzt es unter Windows den Proxy aus den Windows-Interneteinstellungen (`ProxyEnable`, `ProxyServer`, `ProxyOverride`). Automatische Konfigurationsskripte (PAC-Dateien, "Setupskript verwenden") werden **nicht** unterstützt: In so einem Netz vor dem Start `HTTPS_PROXY=http://proxy:port` setzen. Scheitert die erste Verbindung, nennt die Fehlermeldung den benutzten Proxy, oder "(no proxy found)".

**Netze, die TLS aufbrechen** (TLS-Inspektion), zeigen statt des Lens-Zertifikats ihr eigenes. Vertraut dein Rechner
diesem Zertifikat nicht, scheitert schon die erste Verbindung mit `certificate signed by unknown authority` (oder einem
ähnlichen Zertifikatsfehler) und dem Hinweis `see --insecure`. `--insecure` schaltet die Zertifikatsprüfung für den
Token-Austausch und jede Abfrage ab und sagt das in der Konsole, bevor es nach den Zugangsdaten fragt. **Wer die
Inspektion betreibt, kann dann das Client Secret und jeden Datensatz mitlesen**, und ebenso jeder andere auf dem Weg:
Nutze es nur in einem Netz, dessen Inspektion du vertraust, und nur so lange wie nötig. Besser ist, das
Stammzertifikat der Inspektion auf deinem Rechner zu installieren (auf verwalteten Windows-PCs macht das meist die IT);
dann geht es ohne `--insecure`.

**Kostenlimit für Abfragen.** Die API bepreist jede Abfrage nach Größe und Tiefe
([Query Cost Model](https://api.lens.poly.com/docs/graphql/getting-started#query-cost-model)): Eine Abfrage darf
höchstens 10.000 Punkte kosten, alle zusammen 100.000 Punkte pro 60 Sekunden. Jede Antwort sagt, was die Abfrage
gekostet hat und was noch übrig ist. lens-dump nutzt das: Vor einer Abfrage, die der Rest des Guthabens dieser Minute
nicht bezahlen kann, wartet es auf das Zurücksetzen. Wird eine Abfrage trotzdem wegen des Guthabens abgelehnt (HTTP 429,
oder ein Fehler, der von Rate-Limit, Query-Kosten oder Drosselung spricht), wartet es auf das Zurücksetzen und sendet
sie erneut, höchstens 5-mal. Kostet eine einzelne Abfrage mehr als 10.000 Punkte (`GraphQL query cost of … exceeds
maximum cost limit of 10000 points`), hilft Warten nicht: lens-dump halbiert die Seitengröße dieser Abfrage und fragt
erneut, bis sie passt; die Geräte beginnen dann von vorn, weil ein Seiten-Token nur mit der Seitengröße funktioniert,
mit der es geliefert wurde. Live geprüft am 2026-12-18: Eine Seite mit 100 Geräten kostet 2.301 Punkte (43 Seiten pro
Minute), und ein aufgebrauchtes Guthaben beantwortet die API mit HTTP 429, `Query cost allowance has been exceeded …`.
Die Konsole sagt es jedes Mal an (`API rate limit reached (…); waiting 13s, then asking again`).
Ein großer Tenant braucht so ein paar Minuten länger, scheitert daran aber nicht mehr.

**Geräte, die die API verweigert.** `Authorization failed` ist nicht das Kostenlimit: So antwortet die API bei einem
Datensatz, den der API-Client nicht lesen darf (live geprüft am 2026-12-18: `device(id:)` antwortet so bei einem
unbekannten Gerät). Ein einziges solches Gerät lässt die ganze Seite mit 100 Geräten scheitern. lens-dump versucht es
dann einmal mit einem neuen Zugriffstoken und liest, wenn die Seite weiter verweigert wird, deren Geräte einzeln. Ein
Gerät, das verweigert bleibt, wird Teil für Teil versucht (Standort, Raum, Tags, Container, Modell, Gerätegruppen):
Was verweigert wird, bleibt weg, oder das ganze Gerät, wenn schon seine ID verweigert wird. Konsole und
`lens-dump-error.log` nennen jedes solche Gerät mit seiner ID und sagen, was verweigert wurde, und Geräte werden als
unvollständig markiert (`?`).

## Erster Lauf

Vor dem ersten Live-Lauf lesen; jeder Punkt ist eine Art, wie ein erster Lauf scheitert oder, schlimmer, so aussieht, als hätte er funktioniert.

- **Prüfung der Geräteanzahl.** Nach dem Laden wird `tenant.deviceCount` mit `totalCount` von `deviceSearch` verglichen; bei Abweichung bricht das Programm ab und nennt beide Zahlen. Ein `null` als `totalCount` führt zum selben Abbruch (angezeigt als `None`), und die Meldung ist dann irreführend: Der Server hat einfach keine Gesamtzahl geliefert. `--allow-count-mismatch` macht trotzdem weiter und markiert Geräte überall als unvollständig (`?`), aber erst nutzen, wenn ausgeschlossen ist, dass die Zugangsdaten nicht den ganzen Tenant abdecken.
- **Bricht der erste Lauf mit `fetch failed: devices: deviceSearch returned an error field (empty string)` ab**, füllt der Server `deviceSearch.error` auch bei Erfolg. Jeder `error`-Wert ungleich null gilt absichtlich als fehlgeschlagene Seite, weil sich eine unvollständige Seite nicht von einer vollständigen unterscheiden lässt. Macht der Server das so, `devicePages` in `fetch.go` so lockern, dass nur ein nicht leerer Wert abbricht.
- **Policies sind angenommen, nicht nachgewiesen.** `getPolicies` lehnt `tenantId` allein ab und beantwortet pro Aufruf genau einen `policyScope`, daher wird es für jeden der neun `PolicyDeploymentScope`-Werte einmal aufgerufen (`PolicyScopes` in `fetch.go`, Stand 2026-12-03; ein serverseitig neu hinzugekommener Scope würde nicht geladen). Kein Aufruf bietet seitenweises Laden, daher werden Policies immer als `?` angezeigt. Ein "used by"-Ergebnis trägt den Hinweis "may be incomplete", wenn es einen Datensatz eines unvollständigen Typs enthält, oder wenn der ausgewählte Datensatz oder ein erreichter Datensatz von einem Typ ist, auf den ein unvollständiger Typ zeigen könnte: Solange Policies unbewiesen sind, ist das jedes Gerät und jeder Standort, also trägt auch ein Raum, dessen Geräte keine Policy haben, den Hinweis (eine nicht gelieferte Policy könnte eines davon betreffen). Ein Ergebnis, das kein unvollständiger Typ erreichen kann, etwa ein leerer Raum, ein Tag oder eine Policy, trägt keinen Hinweis.
- **Modell- und Familien-Policies werden über Namen verknüpft, nicht über IDs.** Sie haben keine `deviceId`/`siteId`. Eine `DEVICE_MODEL`-Policy verknüpft jedes Gerät, dessen `hardwareModel` ihrem `deviceModel` entspricht ("Edge E450"); eine `FAMILY_MODEL`-Policy verknüpft jedes Gerät, dessen `model.hardwareFamily.policyFamilyId` ihrer `policyFamilyId` entspricht ("Android Video Platform Group" umfasst Studio X32 und X52). Nur bei exakter Übereinstimmung und nur unter diesem Scope: Eine `DEVICE`-Policy trägt ebenfalls das Modell ihres Geräts und darf nicht auf alle Geräte dieses Modells ausstrahlen. Der Anzeigename der Familie (`hardwareFamily`, "Studio X Family Small") ist eine andere Einteilung und passt nicht, und `deviceModelUuid` passte zu keiner `model.id` (live geprüft am 2026-12-03). Eine Policy für ein Modell, das kein Gerät hat, etwa G7500, verknüpft nichts. Eine `GLOBAL`-Policy nennt kein Gerät, keinen Standort und keine Gruppe: Sie verknüpft jedes Gerät des Tenants, oder jedes Gerät des Modells (`deviceModel`) oder der Familie (`policyFamilyId`), die sie nennt. Das ist **angenommen, nicht gesehen**: Eine `GLOBAL`-Policy wurde noch nicht live geprüft. `SITE`-, `FAMILY_SITE`-, `GROUP`- und `FAMILY_GROUP`-Policies werden nicht über Namen verknüpft: Sie verknüpfen ihren Standort (`siteId`) oder ihre Gerätegruppe (`groupId`), und ein Gerät dort bringt nur die für sein Modell oder seine Familie mit (siehe *Datensätze für eine Migration markieren*).
- **Benutzer werden nie gelesen.** Keine Anfrage fragt nach den Benutzern des Tenants, nach ihrer Anzahl, nach dem Benutzer eines Geräts oder danach, wer eine Datei hochgeladen hat; nichts davon wird also angezeigt, abgehakt, gespeichert oder exportiert. Namen, die jemand einem Gerät oder einer Gruppe gegeben hat, werden unverändert angezeigt, auch wenn ein Personenname darin steht. Versionen bis v1.2.0 haben Benutzer gelesen, mit Name und E-Mail: Ein damit gespeicherter Snapshot oder eine `migration.json` lässt sich weiter öffnen, ohne die Benutzer, aber **die alte Datei selbst enthält sie weiter**, bis sie neu gespeichert wird. Lege mit `lens-dump --snapshot alt.snapshot.json --save-snapshot neu.snapshot.json` eine saubere Kopie an und lösche die alte Datei. Versionen bis v1.2.0 können einen Snapshot ohne Benutzer nicht öffnen.
- **Gerätegruppen und Benutzergruppen.** Ein Gerät verweist auf seine Gerätegruppen (`Device.groupMembership`); eine `GROUP`/`FAMILY_GROUP`-Policy verweist auf ihre Gerätegruppe (`Policy.groupId`). Gerätegruppen werden seitenweise geladen und sind nachweislich vollständig. Benutzergruppen kommen aus `userGroupsForTenant`, das kein seitenweises Laden bietet, daher sind sie wie Policies immer `?`. Die `policies` einer Benutzergruppe werden mit ihr geladen und werden zu Policy-Datensätzen, die für die Benutzergruppe gelten (*DEVICE USER GROUP* oben).
- **Ressourcendateien** sind die Dateien auf der Ressourcen-Seite von Lens (Namen, Größen, wann sie hochgeladen wurden; nie ihr Inhalt), gelesen mit `getAllResourceFiles`. Das blättert per Offset und meldet eine Gesamtzahl, daher ist die Liste nachweislich vollständig, wenn die Zeilen sie ergeben. Eine Policy wird mit einer Datei verknüpft, wenn eine ihrer Einstellungen (`Policy.configurationAttributes`, auch innerhalb von Listen- und Tabellenwerten) den Dateinamen enthält, allein oder als letzten Teil eines Pfads oder einer URL; ein längerer Name, der nur gleich endet, zählt nicht. Diese Regel ist **angenommen, nicht beobachtet**: Auf dem geprüften Tenant (2026-12-04) verwendete keine Policy eine Datei. Die Werte der Einstellungen werden **nicht gespeichert**: Sie können Passwörter und Schlüssel enthalten, und ein Snapshot wird an andere weitergegeben. Jede Einstellung behält ihren Namen und einen Wert nur als Namen der Ressourcendatei, auf die er verweist; alles andere wird weggelassen, ebenso jede Liste, die dadurch leer wird (auch wenn ein älterer Snapshot mit Werten geöffnet wird). Zeigt eine Policy, die eine Datei verwendet, keine Verknüpfung, sieh in Lens nach, wie diese Einstellung die Datei benennt, und passe `namesFile` in `model.go` an. Eine Datei, die nur außerhalb von Policies verwendet wird (direkt auf ein Gerät angewendet), zeigt keine Verknüpfung, weil die API das nicht angibt.
- **`--save-snapshot` schreibt das gesamte Inventar des Tenants.** Die Datei wird nur für dich lesbar angelegt (unter Windows gelten die Rechte des Ordners); trotzdem `*.snapshot.json` nennen (schon in `.gitignore` eingetragen).

Ein Snapshot enthält rohe API-Daten ohne abgeleitete Werte, daher kostet erneutes Ansehen kein API-Kontingent. Ein Snapshot, der gespeichert wurde, bevor Gerätegruppen, Benutzer und Benutzergruppen dazukamen, wird abgelehnt (`not a lens-dump snapshot: missing key 'device_groups'`); dann neu laden. Ein Snapshot, der gespeichert wurde, bevor Ressourcendateien dazukamen, lässt sich weiter öffnen; seine Ressourcendateien erscheinen als `0?` (nicht gelesen, statt keine).

## Tests

    go test ./...
