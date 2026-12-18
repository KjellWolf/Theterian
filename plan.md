# Thetherian: Anforderungen

Diese Datei liegt neben der README und ist die verbindliche Liste aller Anforderungen.

## Grundregeln

- R0: Alle Anforderungen des Nutzers werden in dieser Datei dokumentiert. Neue Anforderungen werden angehängt.
- R0.1: Bestehende Einträge werden nicht entfernt. Erledigte Punkte werden nur auf [x] gesetzt, nicht gelöscht.
- R0.2: Anforderungen werden mit der Nutzerformulierung oder einer knappen Fassung festgehalten.
- R0.3: Antworten an den Nutzer sind auf Deutsch, kurz und sachlich.
- R0.4: Keine Emojis.
- R0.5: Keine weiteren Markdown-Dokumente anlegen, außer der Nutzer fordert sie ausdrücklich an.
- R0.6: Dateilinks im Chat als workspace-relative Markdown-Links ohne Backticks.
- R0.7: Kommentare im Code nur, wenn die Absicht sonst unklar ist.
- R0.8: Temporäre Dateien liegen im Workspace-Ordner `tmp/` und werden am Ende entfernt.

## Produktziel

- R1: Thetherian ist eine systemunabhängige Automatisierungsplattform.
- R2: Ansible ist nur ein optionales Nice-to-have. Tasks werden primär im eigenen System angelegt.
- R3: Modulbibliothek in YAML.
- R4: Runbooks bestehen aus Modulen mit Bedingungen (if/then/else).
- R5: Versionierung von Runbooks.
- R6: YAML-Export und YAML-Import von Runbooks.

## Visueller Editor

- R7: Der Editor ist ein Node-Canvas im Stil eines PipeWire-Graphen, kein Listeneditor.
- R8: Bausteine werden per Drag-and-drop auf das Canvas gesetzt.
- R9: Bedingungsblöcke sind ebenfalls Bausteine.
- R10: Bausteine werden durch Ziehen von Linien zwischen Ports verbunden.
- R11: Ein Ablauf muss eine einzige Kette bilden. Schleifen und Verbindungen zu sich selbst werden abgelehnt.
- R12: Bedingungen haben die Zweige Dann (then), Sonst (else) und Weiter.
- R13: Knoten können auf dem Canvas verschoben werden.
- R14: Knoten werden im Inspector bearbeitet, inklusive Entfernen.
- R15: Der Editor erzeugt YAML aus dem Graphen und liest YAML wieder als Graphen ein.

## Validierung

- R16: Ein if-Schritt braucht then oder else.
- R17: Ein Ausdruck in if wird geprüft. Ein leerer Ausdruck wird abgelehnt.
- R18: then und else sind nur zusammen mit if erlaubt.
- R19: Runbook- und Modulnamen müssen dem Muster `[a-z0-9][a-z0-9_.-]{0,62}` entsprechen.
- R20: Parameternamen müssen dem Muster `[a-z_][a-z0-9_]{0,62}` entsprechen.

## Technik

- R21: Go 1.23, Modul `thetherian`.
- R22: HTTP über das net/http ServeMux.
- R23: Datenbank modernc.org/sqlite.
- R24: YAML über gopkg.in/yaml.v3 mit strikter Dekodierung.
- R25: HTML-Templates mit html/template und go:embed.
- R26: In library.html darf in JavaScript niemals `{{` vorkommen.
- R27: Frontend in Vanilla JavaScript.
- R28: CSS-Variablen stehen oben in style.css.
- R29: Port-Klassen im Editor heißen `flow-port`, `flow-port-in`, `flow-port-out`. Der Präfix `port` ist bereits im Dashboard belegt.
- R30: Endpunkte für den Editor: `POST /api/library/runbook/render` und `POST /api/library/runbook/parse`.

## Betrieb

- R31: Deployment mit `docker compose up -d --build`.
- R32: Danach `docker exec -u root thetherian chown thetherian:thetherian /data/thetherian.db`.
- R33: Oberfläche unter http://127.0.0.1/library.
- R34: Browsertests mit Playwright über das lokale node_modules. Testskripte liegen in `tmp/`.
- R35: `go vet ./...` und `go test ./...` müssen grün sein.

## Layout und Canvas

- R36: Alle Seiten nutzen die volle Breite. Der Inhalt bleibt nicht mehr links in einer festen Spalte von 1120px.
- R37: Der Canvas lässt sich mit dem Mausrad und mit Strg + Mausrad in- und auswärts zoomen. Der Zoom erfolgt um die Mausposition.

## Start- und End-Bausteine

- R38: Jeder Ablauf beginnt mit dem festen Baustein "Runbook Init". Er hat nur einen Ausgang, ist nicht entfernbar und wird nicht im YAML gespeichert.
- R39: Standardmäßig wird ein End-Baustein gesetzt. Jeder offene Ausgang erhält automatisch End Normal.
- R40: Die Steuerung enthält die End-Bausteine End Normal, End Fail und End Success.
- R41: End Fail hat einen optionalen eigenen Text. Ohne Text wird der letzte Fehler bzw. die letzte Aktion verwendet.
- R42: End Success wird nach einer Abfrage eingesetzt, ob der Baustein wirklich genutzt werden soll.
- R43: End-Bausteine werden im YAML als `end: normal|success|fail` gespeichert. `message` ist nur bei `fail` erlaubt.
- R44: Der Agent beendet das Runbook bei einem End-Schritt. End Fail meldet das Runbook als fehlgeschlagen.
- R45: Ein End-Baustein hat nur einen Eingang und keinen Ausgang. Ein Ablauf darf nach einem End-Schritt nicht weiterlaufen.

## Testumgebung

- R46: Die Testserver co-testinstanz-01 (f068bdaf35c467742d9f05882707f872) und co-testinstanz-02 (24d6f3a230f31870a444dd21c84782cd) dürfen ohne Rückfrage für Tests genutzt werden. Dazu gehören Agenten-Neustarts, Patch-Läufe, Reboots und Live-Läufe von Runbooks.
- R46.1: Diese Freigabe gilt nur für die beiden genannten Testserver.
- R46.2: Die früheren co-testinstanz-01/-02 existieren nicht mehr. Für die Linux-Agentenabnahme gelten stattdessen ausschließlich die frisch aus Cloud-Init wiederhergestellten Debian-13-Testhosts testhost-01 (10.70.0.25) und testhost-02 (10.70.0.26). Root-SSH erfolgt mit dem bereits in WSL konfigurierten Schlüssel. Live-Enrollment, Tasks, Upgrades und Reboots sind auf diese beiden Hosts und die geplanten Tests beschränkt.

## Listenparameter

- R47: Modulparameter können den Typ `list` haben. Der visuelle Editor zeigt pro Parameter des gewählten Moduls ein Feld. Listenwerte werden kommagetrennt eingegeben und als YAML-Liste gespeichert.
- R47.1: `packages-install` und `packages-remove` deklarieren `package` als Liste mit Default `[curl]`. Bestehende Datenbanken behalten die Version aus dem Seed, bis eine neue Modulversion importiert wird.

## Bibliothek Audit

- R48: Der Bibliotheks-Lauf bietet dieselben Auditfunktionen wie der Legacy-Bereich Playbooks. Im Lauf-Dialog wechselt eine Agent-Auswahl das Log je Instanz einer Gruppe. Ein Audit-Tab zeigt Läufe mit Übersicht und zeitgestempeltem Protokoll je Agent. Ein PDF-Download erzeugt den Bericht je Run.

## Neustart nur bei Bedarf

- R49: Das Runbook `patch-server` startet nur neu, wenn der Host einen Neustart verlangt. Das Modul `reboot_required` meldet changed bei der Marker-Datei `/var/run/reboot-required` (Debian), bei `needs-restarting -r` mit RC 1 (RHEL) oder `zypper -n needs-rebooting` mit RC 102 (SUSE). Der Paketlisten-Schritt steuert den Neustart nicht mehr.

## Status

- [x] R1 bis R6: Backend, Modulbibliothek, Runbook-Modell, Export und Import umgesetzt.
- [x] R7 bis R10: Node-Canvas mit Palette, Drag-and-drop, Bedingungen und Verbindungen umgesetzt.
- [x] R11, R12, R13, R14: Umgesetzt und im Browser geprüft.
- [x] R15: Graph zu YAML und zurück im Browser geprüft (3 Knoten, 2 Kanten).
- [x] R16 bis R20: Validierung umgesetzt.
- [x] R21 bis R33: Umgesetzt und deployt.
- [x] R35: Grün beim letzten Lauf.
- [x] R19 im Visual-Editor: Der Name wird im Canvas direkt geprüft (Browser-Hinweis und Fehlermeldung bei "Prüfen"). Im Browser geprüft.
- [x] Knotenpositionen werden bewusst nicht im YAML gespeichert. Die Seite zeigt das an.
- [x] Temporäre Testdateien aus `/tmp` (Thetherian-bezogen) in den Workspace-Ordner `tmp/` verschoben.
- [x] `tmp/` in `.gitignore` aufgenommen.
- [x] Build-ID im Dockerfile: Hash ohne fehlerhafte Dateiliste. Build ohne sha256sum-Fehler.
- [x] Live-Lauf von patch-server auf co-testinstanz-01 (f068bdaf35c467742d9f05882707f872) und co-testinstanz-02 (24d6f3a230f31870a444dd21c84782cd), je zwei Läufe, alle success=true, je ein Reboot pro Lauf. Offen: `update_result.changed` wird durch den Teilschritt "Paketlisten aktualisieren" auf true gesetzt, daher wird bei jedem Lauf rebootet. Fix noch nicht umgesetzt. Behoben durch R49 (Modul `reboot_required`, Live-Lauf ohne Neustart).
- [x] Bibliotheksliste zeigt nach dem Laden von patch-server 9 Modulzeilen. Im Browser bestätigt.
- [x] R36 und R37: Layout auf volle Breite und Canvas-Zoom. Umgesetzt und im Browser geprüft.
- [x] R38 bis R45: Start- und End-Bausteine inklusive Validierung, Agent und Tests. Umgesetzt, Go-Tests und Browser-Check bestanden.
- [x] R47 und R47.1: Listenparameter im Editor. Go-Tests grün, JavaScript-Syntax geprüft. Deployment und Import von `packages-install` Version 2 erfolgt. Browser-Check bestanden: Feld heißt "package (Liste, kommagetrennt)", Eingabe "curl, git" ergibt `with.package` = `["curl", "git"]`, keine Seitenfehler.
- [x] R49: Neustart nur bei Bedarf. Modul `reboot_required` und Modul `reboot-required` umgesetzt, `patch-server` Version 2 importiert. Go-Tests und Build grün. Agent-Upgrade auf co-testinstanz-01 und -02 (2 von 2 fertig, 0 Fehler). Live-Lauf auf co-testinstanz-01 (Task 91c5e2bc921558adf98ef143a3077825) erfolgreich ohne Neustart, Bedingung `reboot_check.changed` ergibt false. Browser-Check des Runbooks: Knoten "Neustart prüfen" und Bedingung sichtbar, keine Seitenfehler. Der positive Neustart-Zweig ist nur durch Unit-Tests geprüft. Ein Live-Neustart eines Testservers erfolgte nicht, da dafür kein Auftrag vorlag.
- [x] R50: Taskverwaltung. Paket `internal/schedule` mit Tests, Migration 013, Schedule-API mit einmaligem Nachholen verpasster Läufe, Seite `/tasks` mit Lauf-Formular, Kalender, Filtern, Zeitplan-Liste und Audit. Go-Tests, Vet und isolierter authentifizierter Browser-Check grün (24/24); Release-Check baut und prüft diesen Pfad reproduzierbar. Ein Testserver-Live-Lauf bleibt ein betrieblicher Nachweis außerhalb des lokalen Release-Gates.
- [x] R51: Simple-Module (Shell-Skript mit Parametern, kein Agent-Rebuild). Bibliotheksimport über das vorhandene `shell`-/Command-Primitive und deklarierte Parameter ist durch Import-, Validierungs- und Engine-Tests abgedeckt.
- [x] R52: Expert-Module als Release-Build-Vertrag. Container-Build, Build-ID, versionierte Artefakte und SHA-256-Prüfsummen sind reproduzierbar im Release-Gate festgelegt; ein eigenes Modul-SDK ist bewusst nicht Bestandteil von 1.0.
- [x] R53: Dokumentation der Module und Sicherheitshinweis zu Root-Ausführung. In README ergänzt.
- [x] R48: Bibliothek Audit. Deployment durchgeführt. Browser-Check bestanden: Audit-Tab mit 50 Karten und Recap-Tabelle, Agent-Auswahl wechselt das Log, PDF-Download liefert 200 und application/pdf, keine Konsolenfehler. Der Lauf-Dialog mit Agent-Log-Auswahl wurde nicht neu gestartet, da dafür ein Live-Lauf nötig wäre.
- [x] R54: Dropdowns, Checkboxen, Radio-Buttons und Segmented-Controls an das CSS-Design angepasst (globale `select`-Basis, eigene Darstellung für Checkbox und Radio, Klasse `.segmented`). Deployt und am 17.12.2026 im Docker-Browser auf `/tasks` visuell geprüft; keine Seitenfehler.
- [x] R55: Internationalisierung. Standardsprache Englisch (`en_US`), Deutsch als `de_DE`. Locale-Dateien in `internal/i18n/locales/` (YAML, beim Build eingebettet). Auswahl unter Server-Einstellungen. Neue Sprache: eine weitere `.locale`-Datei mit allen Schlüsseln. Go-Tests grün (inkl. Vollständigkeit gegen Englisch). Deployt. HTTP-Prüfung: `lang`, Seitentitel und Schalter Deutsch/Englisch wirken.
- [x] R55.1: Timer in `tasks.html` statt `setInterval` (`pollEvery`). Agents-Seite weiterhin mit `setInterval`.
- [x] R55.2: Die Legacy-Seite `/playbooks` wurde entfernt. Seed-Beschreibungen bleiben fachliche Beispieldaten und werden nicht als UI-Locale behandelt.

## Security-first

- [x] R56: Verwaltungsoberfläche und sämtliche Verwaltungs-APIs benötigen eine authentifizierte lokale Administrator-Sitzung. Ersteinrichtung mit einmaligem, zeitlich begrenztem Bootstrap-Schlüssel, sicheren Passwort-Hashes, Sitzungsablauf, Logout und CSRF-Schutz. Erneute Ersteinrichtung ist ausgeschlossen. Recovery nur lokal; Tests und Deployment erfolgt.
- [x] R57: Eigene CA und TLS für alle extern erreichbaren Verbindungen. Verwaltungs-, Enrollment- und Agentenrouten haben getrennte Listener und Zugriffskontrollen. Kein unsicherer HTTP-Fallback; fehlende Vertrauensbasis verhindert den Start. Deployment erfolgt; HTTP-Port geschlossen und TLS-/mTLS-Grenzen geprüft.
- [x] R58: Einfaches Agent-Onboarding mit kurzlebigem Einmal-Token und lokal erzeugtem privaten Schlüssel. CA-Vertrauen wird vor der Installation über einen vertrauenswürdigen Kanal eingerichtet. Ausstehende Agenten benötigen weiterhin eine Freigabe. Implementiert und automatisiert getestet; reale Neuaufnahme und separate Freigabe auf beiden Debian-13-Testhosts im isolierten Docker-Test erfolgreich.
- [x] R59: Agenten authentifizieren sich mit echten Clientzertifikaten. Zugriff auf Tasks, Ergebnisse, Logs, Reboot und Upgrades ist auf den zugewiesenen Agenten beschränkt. Widerruf, Erneuerung und Ablauf werden durchgesetzt; alte Fingerprints sind keine Authentifizierung. Live-Task auf beiden neu aufgenommenen Agenten erfolgreich; Installationslinks und Zertifikate nach dem Upgrade widerrufen. Widerrufene Agenten werden in der API als `revoked` angezeigt und von Task- und Upgrade-Zielen ausgeschlossen.
- [x] R60: Konfigurationsdateien und indirekte Inhalte in Runbooks, Tasks, Exporten und Berichten sind nur für angemeldete Administratoren oder den zugewiesenen Agenten zugänglich. Klartext in der Datenbank ist bei verschlüsseltem Betriebssystemdatenträger akzeptiert. Anonyme Zugriffe auf Konfigurationen, Runbook-Exporte, Task-Logs und Berichte werden abgewiesen; Agenten erhalten nur zugewiesene Runs über mTLS. Task-Ausgaben werden beim Speichern und zusätzlich bei der Ausgabe auf bekannte Zugangsdatenmuster geprüft und redigiert. Unmarkierte beliebige Freitext-Geheimnisse sind nicht zuverlässig automatisch erkennbar; Konfigurationsdateien bleiben ausdrücklich kein Secret-Store.
- [x] R61: Agent-Upgrades verwenden authentifiziertes HTTPS und prüfen die Integrität; bestehende Entwicklungsagenten werden sicher neu registriert. Neue Sicherheitsgrenzen, Zertifikatsfehler, CSRF, Enrollment, Zuordnung und Migrationen sind automatisiert zu testen und zu dokumentieren. Implementiert und automatisiert getestet; Live-Upgrade auf beiden Debian-13-Testhosts erfolgreich, Reconnect bestätigt und SHA-256 der installierten Binaries stimmt mit dem Docker-Server überein.
- [x] R62: Die Weboberfläche besitzt ein eigenes selbstsigniertes HTTPS-Zertifikat und bleibt unabhängig vom Reverse Proxy direkt erreichbar. Die interne Agenten-CA und Agentenidentitäten bleiben unverändert. Direkte Adressen und Zertifikatserneuerung implementiert; Deployment erfolgt.
- [x] R63: Ein optionaler, nicht auf dem Host veröffentlichter HTTP-Listener erlaubt die Weiterleitung durch einen Reverse Proxy im isolierten Docker-Netz. Externe Browser verwenden HTTPS; Anmeldung und CSRF-Schutz gelten unverändert. Direkte und Proxy-Origin sind explizit konfiguriert. Proxy-Integration automatisiert getestet; auf der aktuellen Instanz standardmäßig deaktiviert.
- [x] R64: Agenten- und Enrollment-Adressen sind unabhängig vom Browser-Hostname konfiguriert. Direktzugriff, Reverse Proxy, Origin-Prüfung und unverändertes Agenten-mTLS sind automatisiert getestet und dokumentiert. Enrollment mit bestehender Agenten-CA nach Deployment sowie reale Neuaufnahme auf beiden Debian-13-Testhosts im isolierten Docker-Test geprüft.
- [x] R65: Admin-Setup und Login funktionieren in Browsern mit selbstsigniertem Webzertifikat; die Origin-Prüfung bleibt aktiv und schützt vor fremden Origins. Referrer-Policy korrigiert, Chromium- und Go-Tests bestanden und Deployment erfolgt.
- [x] R66: Sicheres One-command-Agent-Enrollment: Admin-Befehl mit kurzlebigem Einmal-Token und SPKI-Pin des laufenden Agent-Serverzertifikats; gepinnter CA-, Installer- und Binary-Download, Pinprüfung vor Tokenübertragung, bestehendes mTLS und Freigabe unverändert. Deutsch/Englisch, Dokumentation sowie Replay-, Pin- und isolierte Installationstests umgesetzt und deployt; reale Neuaufnahme auf beiden Debian-13-Testhosts erfolgreich.

## Agent-Enrollment: kontrollierbare Installationskontexte

- R77: Jeder Agent-Installationsvorgang erhält einen zufälligen, kurzlebigen und widerrufbaren Installationslink. Das Secret wird nur gehasht gespeichert, der Download ist begrenzt und erzeugt keinen Klartext-Token in der Datenbank.
- R78: Das Installationsskript prüft HTTPS, SPKI-Pin, CA-Hash, Installer-Hash und Binary-Hash vor der Tokenübertragung. Enrollment bleibt `pending` und erfordert eine separate Admin-Freigabe.
- R79: Admins können Installationslinks jederzeit deaktivieren. Dabei werden Link, Enrollment-Token und Zertifikate gesperrt; zugehörige Agenten erhalten `revoked`, ohne Historie zu löschen.
- R80: Installationskontexte sind in der Agentenoberfläche mit Status, Ablauf, Abrufzähler und Deaktivierungsaktion sichtbar.

## Release 1.0

- R67: Release 1.0 umfasst lokale Runbooks, Agenten, Taskverwaltung, Bibliothek, GitHub-Import, Monitoring-Connectoren, Downtime und Inventar-Abgleich. Abweichungen werden als eigene Anforderung dokumentiert.
- R68: Release-Blocker müssen vor dem 1.0-Tag umgesetzt und durch automatisierte Tests oder dokumentierte Abnahmeschritte nachgewiesen sein. Offene P0- oder P1-Risiken verhindern den Release.
- R69: GitHub-Playbook-Import wird als read-only Synchronisation mit Authentifizierung, Validierung, Versionszuständen, Fehlerbehandlung und Tests umgesetzt.
- R70: Monitoring wird mit mindestens einem unterstützten Connector, manueller Downtime, Inventar-/Fact-Abgleich, Fehler- und Retry-Verhalten sowie API-, UI- und Integrationstests umgesetzt.
- R71: Sensible Werte in Runbooks, Tasks, Exporten, Logs und Reports erhalten ein dokumentiertes Secret-Konzept. Unbeabsichtigte Klartextveröffentlichung wird durch Tests verhindert.
- R72: Öffentliche Verwaltungsinstallationen erhalten ein belastbares Authentifizierungs- und Berechtigungsmodell einschließlich Passwortänderung, Sitzungsverwaltung, CSRF-/Origin-Schutz und Audit-Ereignissen.
- R73: Backups, WAL-Zustand, Migrationen, Upgrades, Restore und Zertifikatsrotation werden automatisiert oder reproduzierbar dokumentiert und mindestens einmal auf einer sauberen sowie einer Upgrade-Installation geprüft.
- R74: Die Release-CI führt Go-Tests, Vet, Build, Browser-Tests, Migration-/Restore-Tests sowie Dependency- und Container-Sicherheitsprüfungen reproduzierbar aus.
- R75: Release-Artefakte sind versioniert, reproduzierbar zuzuordnen und mit Prüfsummen oder Signaturen versehen. Unterstützte Plattformen, Upgrade-Matrix, Changelog und bekannte Einschränkungen sind dokumentiert.
- R76: Browser- und Integrationstests laufen gegen eine isolierte, reproduzierbar eingerichtete Testinstanz mit gültigem Admin-Session-Zustand. Tests dürfen weder eine fremde Instanz voraussetzen noch die Authentifizierung umgehen.

## Release-1.0-Status

- [x] R67: Produktumfang festgelegt und alle enthaltenen Domänen umgesetzt.
- [x] R68: Lokale Release-Gates ohne bekannte P0-/P1-Fehler abgenommen; öffentlicher CI-Lauf und Tag sind externe Veröffentlichungsschritte.
- [x] R69: GitHub-Import umgesetzt und getestet. Read-only-Sync mit optionalem Token, striktem Bundle-Import, Sync-Historie, Fehlerstatus, Kontextabbruch und isoliertem HTTP-Mock-Handler-Test.
- [x] R70: Monitoring umgesetzt und getestet. Prometheus-kompatibler JSON-Connector, Webhook-Payload, Retry, Inventar, Facts und manuelle Downtime mit API-, UI- und isoliertem Mock-Test.
- [x] R71: Secret-Konzept dokumentiert; typische Passwort-, Token-, Secret-, API-Key- und Authorization-Muster werden vor Task-/Audit-Log-Speicherung redigiert und per API-Test geprüft. Bewusste Grenze: Konfigurationsdateien sind kein Secret-Store.
- [x] R72: Authentifizierung, Single-Admin-Berechtigung, Passwortänderung, Sitzungswiderruf, CSRF-/Origin-Schutz und Audit sind implementiert und durch Unit- und Browser-Tests abgenommen.
- [x] R73: Backup, Restore und Migration sind durch einen echten `VACUUM INTO`-Restore-Test abgenommen; Zertifikatsrotation ist über die vorhandenen Renew-Kommandos reproduzierbar dokumentiert.
- [x] R74: Reproduzierbare Release-CI eingerichtet. Workflow führt Dependency-Audit, Go-Tests, Vet, Restore-Test, Build, Browser-Tests, Docker-Build und Artefakt-Upload aus; lokaler Gate-Lauf und `npm audit` sind grün.
- [x] R75: Versionierte und prüfbare Release-Artefakte vorbereitet. Version `1.0.0`, Linux/amd64-Dateinamen, SHA-256-Prüfsummen, Docker-Tag und Betriebsdokumentation sind vorhanden. Das öffentliche Tag/Upload erfordert den externen Repository-Push.
- [x] R76: Isolierte authentifizierte Browser-/Integrationstestinstanz eingerichtet und im Release-Check verwendet. Eigene HTTPS-Testinstanz, PKI, SQLite-Datenbank und Admin-Session; 26 Playwright-Tests bestanden.
- [x] R77: Migration 021, agentindividuelle Install-URL, gehashte Secret-Speicherung, TTL und Abruflimit umgesetzt und per API-Test geprüft.
- [x] R78: Dynamisches Installationsskript mit SPKI-, CA-, Installer- und Binary-Hashprüfung umgesetzt; bestehendes Enrollment bleibt pending und wird separat freigegeben.
- [x] R79: Atomarer Widerruf von Install-Link, Token und Zertifikaten umgesetzt und getestet. Der API-Agentenstatus wird aus dem widerrufenen aktuellen Zertifikat als `revoked` abgeleitet; solche Agenten werden von Task- und Upgrade-Zielen ausgeschlossen. Live-Widerruf nach dem Upgrade auf beiden Testhosts erfolgreich.
- [x] R80: Agentenansicht zeigt Installationskontexte und bietet Deaktivierung an; deutsche und englische Texte ergänzt.

## Hinweise für künftige Instanzen

- Bash: `!` in einzeiligen `node -e`-Befehlen löst Historienerweiterung aus. Skripte in Dateien schreiben.
- Port-Positionen erst messen, wenn der visuelle Editor sichtbar ist.
- Knoten vor dem Ziehen auf Sichtbarkeit im Scroll-Container prüfen. Verschobene Knoten dürfen keine Ports anderer Knoten überdecken.
- Nach Änderungen an Dateien im Workspace den Stand im Status dieser Datei aktualisieren.

## Umsetzungsplan: offene Aufgaben

### Produkt- und Sicherheitsabnahme

- [x] R60.a: Die Verwaltungsoberfläche und registrierten Verwaltungs-APIs laufen über den authentifizierten Browser-Handler. Agentenverbindungen verwenden einen getrennten mTLS-Handler.
- [x] R60.b: Eine Basis-Redaktion für Passwort-, Token-, Secret-, API-Key- und Authorization-Muster sowie ein gezielter Unit-Test sind vorhanden.
- [x] R54: Dropdowns, Checkboxen, Radio-Buttons und Segmented-Controls im Docker-Browser visuell geprüft.
- [x] R60.c: Zugriffswege über Admin-Handler und Agent-mTLS-Handler geprüft. Integrationstests decken anonyme Config-/Export-/Log-/Report-Zugriffe sowie fremde Agenten-Runs ab.
- [x] R60.d: Redaktion um verschachtelte Kontextfelder, JSON-/Klartext-Zuweisungen, Bearer-/Basic-Header, mehrzeilige Werte und Werte mit Leerzeichen ergänzt und getestet.
- [x] R60.e: Task-Logs, Fehler einschließlich Reboot-Zwischenzustand, Audit-Datei, Taskliste, Recap und PDF-Bericht mit repräsentativen Zugangsdaten geprüft; auch bereits gespeicherte Logs werden bei API-/Report-Ausgabe redigiert. Go-Tests und Vet bestanden.

### Externe Release-Schritte

- [x] Pre-Release `v1.0.0-rc.1`: Aktualisierte Docker-, Go-, Node.js- und Playwright-Versionen validiert; Commit und Tag veröffentlicht, CI und Image-Publikation erfolgreich, Release-Artefakte anhand der SHA-256-Prüfsummen geprüft. Das Pre-Release überschreibt `latest` nicht.
- [x] Pre-Release `v1.0.0-rc.2`: Compose- und Konfigurationsstand für IPv4 veröffentlicht; Go erzeugte aus `0.0.0.0` jedoch weiterhin einen dualen Socket, deshalb durch `v1.0.0-rc.3` ersetzt.
- [x] Pre-Release `v1.0.0-rc.3`: IPv4- und IPv6-Sockets anhand der konfigurierten Adressfamilie mit `tcp4` beziehungsweise `tcp6` erzwungen; Tag und Image veröffentlicht.
- [x] Pre-Release `v1.0.0-rc.4`: Aktualisierbare Bibliotheks-Seeds, eine geführte Host-Aktualisierung, neue Bedingungs-Shortcuts und die automatische Default-Agentengruppe veröffentlicht.
- [x] Pre-Release `v1.0.0-rc.5`: Verständliche Neustartbedingungen, konsistent englische Seed-Inhalte und automatischen PDF-Zeilenumbruch veröffentlicht.
- [x] Pre-Release `v1.0.0-rc.6`: Gruppenmitgliedschaften sicher entfernbar gemacht und versehentliche Zertifikatssperren getrennt; veröffentlicht.
- [ ] Pre-Release `v1.0.0-rc.7`: Vollständige Agenten-Zertifikat-Recovery, stabile öffentliche Agentenversionen und geprüfte Inaktivitäts-Timeouts validieren, taggen und veröffentlichen.
- [ ] R68: Öffentlichen CI-Lauf für den Release prüfen und den 1.0-Tag erst nach erfolgreichem Lauf veröffentlichen.
- [ ] R75: Version `1.0.0` und vorbereitete Release-Artefakte samt Prüfsummen im öffentlichen Repository veröffentlichen.
