# thetherian

Leichtgewichtiges, Docker-basiertes Linux-Verwaltungssystem mit Go-Backend, Agenten, SQLite und mTLS.

## Lokale Befehle

```sh
make test
make vet
make build
# Nach Start einer passenden lokalen Instanz:
make e2e
```

`make dev` startet ebenfalls den TLS-Server und benötigt eine initialisierte Agent-PKI, eine migrierbare Datenbank und passende Browser-Origins; es gibt keinen öffentlichen HTTP-Entwicklungsmodus. Die bestehende `.env.example` enthält auch alte, vom Server nicht verwendete TLS-/Lebensdaueroptionen und ist keine vollständige Bootstrap-Anleitung.

## Ports und Sicherheit

- `443/tcp`: HTTPS für Browser, Anmeldung, Verwaltung und authentifizierte Downloads.
- `44322/tcp`: HTTPS für einmaliges Agent-Enrollment, ohne Client-Zertifikat.
- `44323/tcp`: HTTPS mit verpflichtendem, von der CA geprüftem Agent-Client-Zertifikat für Agent-Anfragen.

Port 80 wird nicht veröffentlicht und es gibt keinen HTTP-Redirect; die Browser-Adresse deshalb ausdrücklich mit `https://` öffnen. Firewall/VPN so konfigurieren, dass nur Administratoren den Web-Port und nur vorgesehene Agenten 44322/44323 erreichen. Compose veröffentlicht diese Ports standardmäßig auf allen Host-Adressen. Der Web-Hostport und seine Bind-Adresse sind mit `WEB_HOST_PORT` und `WEB_BIND_ADDRESS` einstellbar; der Containerport bleibt 443. Der optionale Proxy-HTTP-Listener ist standardmäßig deaktiviert und wird nicht auf dem Host veröffentlicht. Docker- und Host-Administratoren haben Zugriff auf Daten und Schlüssel. Der Healthcheck verbindet sich ausschließlich lokal per TCP mit den drei TLS-Listenern; er prüft weder Zertifikate noch Authentifizierung oder Anwendungsbereitschaft und schafft keinen öffentlichen Health-Endpunkt.

## Erstinstallation mit Compose

Beispiel für direkten Browser-Zugriff: `thetherian.example.org` durch den tatsächlich auflösbaren Servernamen ersetzen. Der Agentenname muss für Agenten erreichbar und im Agent-Serverzertifikat als SAN enthalten sein. Für Agenten-IP-Zugriffe zusätzlich `-ip IP` an `pki-init` übergeben. Das Web-Zertifikat ist davon getrennt. Alle folgenden Compose-Befehle im Projektverzeichnis ausführen. Die Befehle verwenden ausdrücklich den Projektnamen `theterian`, damit Volume- und Imagename eindeutig sind.

1. In `.env` die exakte Browser-Origin und die vom Agenten erreichbare Serveradresse eintragen, bei abweichendem HTTPS-Port einschließlich Port in der Browser-Origin:

  ```dotenv
  BROWSER_ORIGIN=https://thetherian.example.org
  WEB_TLS_NAMES=localhost,127.0.0.1,thetherian.example.org
  SERVER_ADDRESS=thetherian.example.org
  TZ=Europe/Berlin
  ```

  `.env` wird von Compose für die Variablenersetzung und über `env_file` als Container-Umgebung gelesen. `BROWSER_ORIGIN` ist die primäre vollständige HTTPS-Origin ohne abschließenden Schrägstrich; der Standard ist `https://127.0.0.1`. `BROWSER_ORIGINS` ergänzt optional eine kommagetrennte Liste weiterer HTTPS-Origins. Jede verwendete Browser-Adresse muss einschließlich abweichendem Port genau einer zugelassenen Origin entsprechen. `WEB_TLS_NAMES` enthält kommagetrennte DNS-Namen und IPs für den direkten Web-Zugriff, ohne Schema oder Port; Standard ist `localhost,127.0.0.1`. Der Hostname der primären `BROWSER_ORIGIN` wird zusätzlich aufgenommen, Hosts aus `BROWSER_ORIGINS` nicht. `SERVER_ADDRESS` ist ein DNS-Name oder eine IP ohne Schema, Port oder Pfad und dient als Fallback, solange keine Serveradresse in den UI-Einstellungen gespeichert ist; sein Standard ist `127.0.0.1`. In den UI-Einstellungen ebenfalls die für Agenten erreichbare Adresse setzen.

  Für einen anderen Web-Hostport etwa `WEB_BIND_ADDRESS=127.0.0.1` und `WEB_HOST_PORT=8443` in `.env` setzen und für diesen direkten Zugriff `BROWSER_ORIGIN=https://127.0.0.1:8443` verwenden. Der Port gehört zur Origin, nicht zu `WEB_TLS_NAMES`. Die fest gesetzten Compose-Containerwerte `WEB_HTTPS_ADDR`, `AGENT_DEPLOY_ADDR`, `AGENT_CONNECTION_ADDR`, `DB_PATH`, `PKI_DIR` und `MIGRATIONS_DIR` überschreiben gleichnamige Werte aus `env_file`. Origins und `WEB_PROXY_HTTP_ADDR` werden dagegen nicht durch Compose überschrieben. Shell-Variablen wirken auf die Compose-Ersetzung, werden aber ohne entsprechenden `environment`-Eintrag nicht automatisch an den Container weitergegeben; Serveroptionen in `.env` oder einem expliziten Compose-Override setzen. `AGENT_PUBLIC_ORIGIN` und `ENROLLMENT_PUBLIC_ORIGIN` bei Nichtverwendung weglassen, nicht leer setzen: Ein explizit leerer Wert ist ungültig.

2. Image bauen und ein dauerhaftes Volume anlegen. Ein bestehendes Volume niemals für eine Neuinstallation löschen, bevor dessen Daten gesichert und geprüft sind:

  ```sh
  docker compose -p theterian build
  docker volume create theterian_thetherian-data
  ```

3. Einmalig Agent-CA und Agent-Serverzertifikat in einem isolierten Container ohne Netzwerk erzeugen. Das Verzeichnis `/data/pki` muss neu beziehungsweise leer sein; der Exportpfad darf noch nicht existieren. Weitere `-dns` und `-ip` sind wiederholbar:

  ```sh
  docker run --rm --network none \
    --mount source=theterian_thetherian-data,target=/data \
    --entrypoint /usr/local/bin/pki-init theterian-thetherian \
    -dir /data/pki -ca-export /data/thetherian-ca.pem \
    -dns thetherian.example.org
  ```

  Das Image besitzt einen Server-`ENTRYPOINT`: Für Hilfsprogramme immer `--entrypoint` verwenden, nicht nur den Programmnamen als Argument anhängen. Die selbstsignierte CA und der Server-Schlüssel liegen unverschlüsselt in `/data/pki/ca.pem` und `/data/pki/server.pem` (Verzeichnis 0700, Dateien 0600). Nur `/data/thetherian-ca.pem` ist der öffentliche Export; **nie** die privaten PKI-Dateien verteilen. Es gibt keine getrennte Offline-Root-/Intermediate-CA: Der CA-Schlüssel ist zur Laufzeit im Server verfügbar.

4. Server starten, damit Datenbank und Migrationen angelegt werden. Erst danach kann `auth-bootstrap` die vorhandene, migrierte Datenbank verwenden:

  ```sh
  docker compose -p theterian up -d
  docker compose -p theterian logs --tail=50 thetherian
  docker compose -p theterian exec -T thetherian /usr/local/bin/auth-bootstrap \
    -db /data/thetherian.db -origin https://thetherian.example.org
  ```

  `exec` startet das Programm direkt im laufenden Container; bei `docker run` oder `docker compose run` ist dagegen `--entrypoint /usr/local/bin/auth-bootstrap` erforderlich. Das einmalig ausgegebene Administrator-Setup-Token nicht in Logs, Chat oder Shell-History speichern. Es gilt 15 Minuten; ein neues Token ersetzt das vorherige. Nach angelegtem Administrator ist kein erneuter Bootstrap als Passwort-Reset möglich.

5. Optional den öffentlichen Agent-CA-Export für unabhängige Prüfungen abrufen:

  ```sh
  docker compose -p theterian cp thetherian:/data/thetherian-ca.pem ./thetherian-ca.pem
  openssl x509 -in ./thetherian-ca.pem -noout -fingerprint -sha256
  ```

  Beim ersten Serverstart wird separat ein selbstsigniertes Web-Zertifikat in `/data/webtls/web.pem` erzeugt. Direkte Browser-Zugriffe zeigen deshalb zunächst eine Zertifikatswarnung; die Agent-CA vertraut diesem Zertifikat nicht. Identität und Fingerabdruck des **öffentlichen Web-Zertifikats** unabhängig prüfen und es nur nach der passenden Browser-/Betriebssystemrichtlinie vertrauen; die PEM-Datei enthält auch den privaten Schlüssel und darf nicht verteilt werden. Keine Warnung unbesehen wegklicken und keine TLS-Prüfung abschalten. Alternativ den unten beschriebenen Proxy mit Betreiberzertifikat verwenden. Anschließend `https://thetherian.example.org/_auth/setup` öffnen, Token, Administratorname und Passwort eingeben und sich bei `/_auth/login` anmelden. Das Passwort benötigt mindestens 12 Bytes. Browser-Uhrzeit, SAN und Origin müssen stimmen.

Die SQLite-Datenbank, Agent-PKI und Web-TLS-Datei liegen im persistenten Volume unter `/data`; `audit/` ist separat eingebunden und Migrationen werden aus dem schreibgeschützt eingebundenen Projektverzeichnis gelesen. Das Volume nicht mit `docker compose down -v` entfernen.

## HTTPS-Reverse-Proxy im Docker-Netzwerk

Der Proxy terminiert externes HTTPS mit einem vom Betreiber bereitgestellten, für `proxy.example` gültigen Zertifikat. Das folgende Beispiel nutzt intern ausschließlich HTTP zu `thetherian:8080`; es verschlüsselt oder authentifiziert diese Verbindung nicht. Nur vertrauenswürdige Container in diesem Netzwerk zulassen: Andere Container können den Listener direkt erreichen, Anfragen mit passendem Host senden und Daten einschließlich Cookies mitlesen. Kein Host-Portmapping für 8080 hinzufügen. Auf einem nicht vertrauenswürdigen Netzwerk ist dieses HTTP-Beispiel ungeeignet; dort eine separat abgesicherte, verschlüsselte Verbindung verwenden und die Architektur vor Einsatz prüfen. Forwarded-Header werden vom Backend nicht als Vertrauensnachweis verwendet.

Bei einer Neuinstallation in `.env` den direkten Web-Zugang auf localhost legen, damit der Proxy Host-Port 443 belegen kann. Für Agenten weiterhin den tatsächlich erreichbaren Agent-Servernamen konfigurieren:

```dotenv
WEB_BIND_ADDRESS=127.0.0.1
WEB_HOST_PORT=8443
BROWSER_ORIGIN=https://127.0.0.1:8443
SERVER_ADDRESS=thetherian.example.org
```

Die zusätzliche Compose-Datei `compose.override.yaml` im Projektverzeichnis anlegen. `./nginx.conf` ist die unten gezeigte Datei; `./proxy-certs/fullchain.pem` und `./proxy-certs/privkey.pem` sind das Betreiberzertifikat und sein geschützter privater Schlüssel. Docker Compose lädt die Override-Datei automatisch:

```yaml
services:
  thetherian:
    environment:
      WEB_PROXY_HTTP_ADDR: ":8080"
      BROWSER_ORIGINS: "https://proxy.example"
  proxy:
    image: nginx:alpine
    restart: unless-stopped
    ports:
      - "443:443"
    volumes:
      - ./nginx.conf:/etc/nginx/nginx.conf:ro
      - ./proxy-certs:/etc/nginx/certs:ro
    depends_on:
      - thetherian
```

Vollständige `nginx.conf`:

```nginx
events {}
http {
    server {
        listen 443 ssl;
        server_name proxy.example;

        ssl_certificate /etc/nginx/certs/fullchain.pem;
        ssl_certificate_key /etc/nginx/certs/privkey.pem;
        ssl_protocols TLSv1.2 TLSv1.3;

        location / {
            proxy_pass http://thetherian:8080;
            proxy_http_version 1.1;
            proxy_set_header Host $http_host;
        }
    }
}
```

DNS, Zertifikat, Firewall und Netzwerkzugriff vor Inbetriebnahme prüfen. Der Proxy leitet den ursprünglichen Host einschließlich eines gegebenenfalls vorhandenen Ports weiter; die Origin muss dazu exakt passen. Für das Setup-Token `auth-bootstrap -db /data/thetherian.db -origin https://proxy.example` im Container ausführen und `https://proxy.example/_auth/setup` verwenden. Das Token bleibt geheim und einmalig verwendbar. Der direkte Fallback `https://127.0.0.1:8443` ist nur lokal erreichbar und verwendet das separate selbstsignierte Web-Zertifikat. Bei einem bereits vorhandenen Web-Zertifikat können geänderte SANs einen Start verhindern; keine vorhandenen Daten löschen, sondern zuerst das unten beschriebene Lifecycle-Verfahren klären. Enrollment und Agenten-mTLS bleiben auf 44322/44323 und verwenden weiterhin die Agent-CA; der Web-Proxy ersetzt weder ihre Zertifikate noch ihre erreichbaren URLs.

## Agenten sicher aufnehmen

In der authentifizierten Oberfläche unter **Agenten** im Tab **Enrollment** einen agentindividuellen Installationslink erzeugen. Der angezeigte kurze `wget`-Befehl lädt zuerst die öffentliche CA über den selbstsignierten Enrollment-Endpunkt und prüft ihren eingebetteten SHA-256-Hash. Danach lädt `wget` das Installationsskript mit dieser CA als Vertrauensanker und führt es aus. Das Skript prüft zusätzlich SPKI-Pin, CA, Installer-Hash und Binary-Hash, bevor es das Enrollment-Token überträgt. Anschließend den neuen Agenten in der UI freigeben; ohne Freigabe führt er keine Aufgaben aus. Bei einer erneuten Installation wird eine vorhandene Agentenidentität beibehalten, Binary, CA und Service werden aktualisiert. Für eine vorhandene `agent.conf` fragt der Installer vor dem Überschreiben nach; bei einer Ablehnung bleibt die bestehende Konfiguration erhalten.

Jeder Link ist eine zufällige Bearer-Capability mit 15 Minuten Gültigkeit und begrenzter Abrufzahl. In der Agentenansicht werden aktive Installationskontexte mit Ablauf und Abrufzähler angezeigt. **Deaktivieren** sperrt den Link, das zugehörige Enrollment-Token und bereits ausgestellte Zertifikate sofort. Ein zugehöriger Agent erhält den Status `revoked`; seine Zertifikats- und Installationshistorie bleibt zur Prüfung erhalten. Die URL darf deshalb nur über einen vertrauenswürdigen Kanal weitergegeben werden und kann in Shell-, Proxy- oder Zugriffslogs sichtbar werden.

Der Befehl enthält den SHA-256-Hash der öffentlichen CA sowie einen SHA-256-SPKI-Pin des beim Serverstart geladenen Agent-Serverzertifikats. Der erste CA-Download verwendet bei `wget` technisch notwendigerweise `--no-check-certificate`, wird aber vor jeder weiteren Verwendung gegen den bekannten CA-Hash geprüft. Danach erfolgt der Skript-Download mit `--ca-certificate`; das Skript prüft zusätzlich denselben SPKI-Pin. Diese Vertrauensdaten kommen aus der authentifizierten Admin-Oberfläche, nicht aus der ersten Verbindung zum Enrollment-Endpunkt. Die Identität des Admin-Zugangs muss deshalb vor dem Kopieren verlässlich geprüft sein; den Befehl nur über einen authentifizierten Kanal zum richtigen Host bringen. Redirects werden nicht akzeptiert. Nach einem Serverzertifikatwechsel mit neuem Schlüssel einen neuen Befehl erzeugen; alte Befehle schlagen fehl. Änderungen der PKI werden erst nach Serverneustart wirksam.

**Geheimhaltung:** Der Installationslink enthält das Capability-Secret und kann in Shell-History, Terminal- oder Proxy-Aufzeichnungen sichtbar werden. Nur auf vertrauenswürdigen Systemen verwenden und bei Verdacht sofort in der Agentenansicht deaktivieren. Das Token wird serverseitig nur als Hash gespeichert und beim Enrollment atomar einmalig verbraucht. Antworten mit Installationsdaten sind als `no-store` markiert.

Die HTTPS-Prüfung schützt nicht vor kompromittiertem Admin-Zugang, Server oder Zielhost und ersetzt keine unabhängige Signaturprüfung der ausgelieferten Artefakte. Die vom Server bereitgestellte Binary muss zur Architektur des Zielhosts passen. Der Agent erzeugt seinen privaten Schlüssel lokal; `identity.json` ist vertraulich. Client-Zertifikate gelten 24 Stunden; auch noch nicht freigegebene Agenten versuchen die Erneuerung ab sechs Stunden vor Ablauf über mTLS. Nach Ablauf, Ablehnung oder Verlust der Identität ist eine erneute Aufnahme nötig.

## Upgrade und Wiederherstellung

- Vor einem Upgrade ein konsistentes SQLite-Backup einschließlich WAL-Zustand sowie ein geschütztes Backup von `/data/pki`, `/data/webtls` und `audit/` erstellen und Wiederherstellung testen. Private Schlüssel und Datenbank vor unbefugtem Zugriff schützen. Bei Offline-Sicherungen Server zuvor kontrolliert stoppen; laufende SQLite-Dateien nicht unkoordiniert kopieren.
- Alte HTTP-Agenten können sich nicht mehr verbinden. Dienst auf jedem Host stoppen, bisherige Konfiguration, Binary und Zustand geschützt sichern, bestehende Installation einschließlich eventuell vorhandener Identität kontrolliert entfernen oder aus dem Weg nehmen und anschließend mit neuer Binary, CA und einmaligem Token wie oben neu aufnehmen. Der Installer überschreibt bestehende Dateien absichtlich nicht. Die Neuaufnahme erzeugt eine neue Agentenidentität; Freigabe, Gruppen und Zuordnungen prüfen und den alten Eintrag erst nach Prüfung bereinigen.
- UI-gesteuerte Binary-Upgrades verwenden für freigegebene Agenten mTLS auf 44323; der Agent prüft Origin und SHA-256 des angekündigten Downloads. Ohne `AGENT_PUBLIC_ORIGIN` leitet der Server die Upgrade-Origin aus der in der UI gespeicherten Serveradresse und dem Agent-Listener-Port ab; nur ohne gespeicherte Adresse dient `SERVER_ADDRESS` als Fallback. Für einen abweichenden öffentlich erreichbaren Namen oder Port kann in `.env` beispielsweise `AGENT_PUBLIC_ORIGIN=https://thetherian.example.org:44323` gesetzt werden. Analog überschreibt `ENROLLMENT_PUBLIC_ORIGIN` die angezeigte Enrollment-Origin, etwa `https://thetherian.example.org:44322`; ansonsten werden Serveradresse und Enrollment-Listener-Port verwendet. Diese HTTPS-Origins müssen für Agenten erreichbar und vom Agent-Serverzertifikat abgedeckt sein. Sie dürfen keine Zugangsdaten, Query oder Fragment enthalten; leere oder ungültige Angaben verhindern die jeweilige Origin-Ermittlung. Nur bei Bedarf setzen und ansonsten vollständig weglassen. Nach Änderungen an `.env` den Container mit `docker compose -p theterian up -d` neu erstellen. Der UI-Befehl setzt `THETHERIAN_UPGRADE_URL` auf die Agent-Origin; der Installer schreibt daraus `upgrade_address`. Sie muss exakt mit der vom Server angekündigten Origin übereinstimmen. Ohne passende `upgrade_address` scheitert das Upgrade. Der Hash schützt vor Abweichungen zwischen Ankündigung und Download, nicht vor einem kompromittierten Server; Architektur und Rollout-Ergebnis prüfen.
- Agent-CA und Agent-Serverzertifikat werden beim Start nicht automatisch erzeugt oder erneuert. Das Agent-Serverzertifikat gilt bei `pki-init` 365 Tage, die CA zehn Jahre. Das separate selbstsignierte Web-Zertifikat wird beim ersten Start erstellt und gilt standardmäßig 365 Tage, wird aber nicht automatisch erneuert. Beide Ablaufdaten überwachen. `TLS_CERT_FILE` und `TLS_KEY_FILE` sind kein funktionierender Ersatz.
- Bei verlorener oder beschädigter Agent-PKI den Server stoppen und die ursprüngliche PKI aus einem vertrauenswürdigen Backup mit korrekten Rechten wiederherstellen. Keine neue CA über die alte legen: Eine neue CA erfordert eine geplante Neuverteilung des Vertrauens an Agenten sowie gegebenenfalls Neuaufnahme. Bei fehlgeschlagenem `pki-init` zuerst den Zustand prüfen; es kann eine teilweise initialisierte PKI verbleiben. Der öffentliche CA-Export lässt sich bei erhaltener PKI mit `pki-init -dir /data/pki -ca-export /data/neuer-ca-export.pem -export-only` und passendem `--entrypoint` erneut erzeugen; die Zieldatei darf noch nicht existieren.
- Es gibt derzeit keine Passwortänderung oder Mehrbenutzerverwaltung. Recovery ersetzt das Administratorkonto, stellt aber dessen bisheriges Passwort nicht wieder her. Zugang und Wiederherstellung vor Produktivbetrieb organisatorisch planen. Rate Limits ersetzen keine Firewall; kompromittierter Host, Docker-Zugang oder CA-Schlüssel gefährden alle Agenten.

### Web-Zertifikat verwalten

Das Web-Zertifikat und sein privater Schlüssel liegen gemeinsam in `/data/webtls/web.pem` (Verzeichnis 0700, Datei 0600; `WEB_TLS_DIR` kann das Verzeichnis ändern). Beim Start wird vorhandenes Material weder ersetzt noch automatisch erneuert. Ungültige oder abgelaufene Zertifikate und Abweichungen zwischen vorhandenen SANs und der aktuellen Kombination aus `WEB_TLS_NAMES` und primärem `BROWSER_ORIGIN` verhindern den Start. Änderungen an diesen Namen deshalb vorher planen und bestehendes Material geschützt sichern; zusätzliche `BROWSER_ORIGINS` ändern die Web-SANs nicht. Die Agent-CA oder `pki-init -renew-server` erneuern das Web-Zertifikat nicht.

Zur ausdrücklichen Erneuerung beziehungsweise Änderung der SANs den Server stoppen und die gleichen Einstellungen wie beim anschließenden Start verwenden:

```sh
docker compose build thetherian
docker compose stop thetherian
docker compose run --rm --no-deps --entrypoint /usr/local/bin/webtls-renew thetherian
docker compose up -d --no-build thetherian
```

Das Werkzeug ersetzt nur ein vorhandenes intaktes Web-Zertifikat, auch wenn dieses bereits abgelaufen ist. Es ändert weder die Agenten-CA noch Agentenzertifikate. Clients müssen das neue selbstsignierte Zertifikat gegebenenfalls erneut vertrauen. Bei einem Proxy dessen Betreiberzertifikat separat überwachen und erneuern.

### Agent-Serverzertifikat erneuern

Vorher die PKI geschützt sichern und sicherstellen, dass kein anderer Prozess gleichzeitig in `/data/pki` schreibt. Die bestehende CA und `server.pem` müssen vorhanden und gültig beziehungsweise für die Erneuerung geeignet sein; eine abgelaufene CA, fehlende oder beschädigte PKI wird dadurch nicht repariert. Das neue Zertifikat kann die CA nicht überdauern. `-renew-server` verändert die CA nicht, übernimmt aber auch keine bisherigen SANs: **alle bisher benötigten DNS-Namen und IP-Adressen unverändert** erneut mit wiederholtem `-dns` und `-ip` angeben. Das Beispiel gilt nur, wenn der angegebene Name der einzige benötigte SAN ist. `-ca-export` und `-export-only` dürfen nicht mit `-renew-server` kombiniert werden.

```sh
docker compose -p theterian exec -T thetherian /usr/local/bin/pki-init \
  -dir /data/pki -renew-server -dns thetherian.example.org
docker compose -p theterian restart thetherian
```

Den Neustart nur nach erfolgreicher Erneuerung ausführen: Der laufende Server lädt das neue Agent-Serverzertifikat nicht automatisch. Danach Agent-Zertifikat, SANs und Erreichbarkeit von Enrollment und Agenten prüfen. Bei einem Fehler den PKI-Zustand prüfen und gegebenenfalls aus dem vertrauenswürdigen Backup wiederherstellen. `exec` führt das Programm direkt aus; bei einem separaten `docker run` oder `docker compose run` muss der Server-Entrypoint mit `--entrypoint /usr/local/bin/pki-init` ersetzt und dasselbe persistente Volume eingebunden werden. Ist der Server beispielsweise wegen eines abgelaufenen Agent-Serverzertifikats gestoppt, kann die Erneuerung stattdessen ohne Netzwerk erfolgen:

```sh
docker run --rm --network none \
  --mount source=theterian_thetherian-data,target=/data \
  --entrypoint /usr/local/bin/pki-init theterian-thetherian \
  -dir /data/pki -renew-server -dns thetherian.example.org
docker compose -p theterian up -d
```

Auch hier die vollständige bisherige SAN-Liste angeben und den Server nur nach erfolgreicher Erneuerung starten.

### Administratorzugang wiederherstellen

Recovery erfordert eine vorhandene, migrierte Datenbank und ein bestehendes Administratorkonto. Nur auf einem vertrauenswürdigen Host mit geschützter Konsole ausführen: Lokaler Datenbank- oder Docker-Zugriff kann die Authentifizierung ohnehin umgehen. Zuvor ein konsistentes Backup erstellen und unbefugten Zugriff ausschließen. Der Befehl löscht das Administratorkonto, widerruft **alle** Sitzungen und setzt Authentifizierungs-Ratelimits zurück; bereits autorisierte laufende Anfragen können dennoch abgeschlossen werden.

```sh
docker compose -p theterian exec -T thetherian /usr/local/bin/auth-bootstrap \
  -db /data/thetherian.db -origin https://thetherian.example.org -recover
```

Die Origin muss einer der für den verwendeten Zugang konfigurierten Browser-Origins entsprechen, einschließlich eines abweichenden HTTPS-Ports. Das einmalig auf stdout ausgegebene geheime Token weder protokollieren noch weitergeben; es ist 15 Minuten gültig und nur einmal verwendbar. Unmittelbar über den zu dieser Origin gehörenden Pfad `/_auth/setup` einen neuen Administrator einrichten und danach erneut anmelden. Bei `docker run` oder `docker compose run` stattdessen `--entrypoint /usr/local/bin/auth-bootstrap` verwenden und dieselbe Datenbank im persistenten Volume bereitstellen.

## Versionierte Konfigurationsdateien

Die Konfigurations-API verwendet JSON. Der Anzeigename identifiziert die Konfiguration unabhängig vom Originaldateinamen und darf bis zu 128 UTF-8-Bytes umfassen; Dateinamen dürfen bis zu 255 UTF-8-Bytes umfassen. Beide dürfen keine Pfadtrenner, Steuerzeichen oder führenden beziehungsweise abschließenden Leerzeichen enthalten. Inhalte sind UTF-8-Text mit höchstens 1 MiB; leere Dateien sind erlaubt. Der Anzeigename dient auch als fester Runbook-Verweis und kann nachträglich nicht umbenannt werden.

- `GET /api/library/configs` liefert ein Array aus `{ "name", "filename", "version", "updated_at" }`; `version` und `filename` gehören zur höchsten vorhandenen Versionsnummer, `updated_at` ist ein Unix-Zeitstempel in Sekunden. Die Liste enthält keinen Dateiinhalt.
- `POST /api/library/configs/{name}/versions` erwartet `{ "filename": "docker-compose.yml", "content": "..." }` und liefert `{ "name", "filename", "version", "content" }`. Neue Kombinationen aus Inhalt und Dateiname ergeben HTTP 201, bereits vorhandene HTTP 200 mit ihrer bestehenden Version. Ohne `filename` wird aus Kompatibilitätsgründen `name` verwendet.
- `GET /api/library/configs/{name}/versions/{version}` liefert dieselbe Objektstruktur für eine explizite positive Version. Es gibt keinen `latest`-Alias. Ungültige Eingaben ergeben HTTP 400, unbekannte Versionen HTTP 404; zu große Request-Bodies ergeben HTTP 413.

Ein Runbook kann eine konkrete Version direkt verwenden:

```yaml
apiVersion: thetherian/v1
kind: Runbook
name: deploy-example
steps:
  - module: config-deploy
    with:
      config_name: example.conf
      config_version: 1
      dest: /etc/example.conf
      owner: root
      group: root
      mode: "0644"
      validator: nginx
      service: nginx
```

`config-deploy` ist ein eingebauter Runbook-Schritt ohne eigene Modulversion. `config_name` und `config_version` müssen feste Literale sein und beim Import existieren; `dest` ist der vollständige Zielpfad. Im visuellen Editor ergänzt ein mit `/` endendes Zielverzeichnis automatisch den Dateinamen der ausgewählten Version. `owner`, `group`, `mode`, `validator` und `service` sind optional. Der Agent führt das bestehende Primitive `config_deploy` aus; dessen Validator unterstützt `nginx` und `sshd`, und `service` setzt einen Validator voraus. Runbook-Exports und Tasks enthalten genau die referenzierten Konfigurationen beider Condition-Zweige. Bestehende Bundles ohne Konfigurationen bleiben lesbar. Ein Import von Bundles mit eingebetteten Konfigurationen wird ausdrücklich abgelehnt; Dateien müssen zuerst über die API angelegt werden.

Dateiinhalte werden im Klartext in SQLite und in Task-Bundles gespeichert und an die Zielagenten übertragen. Diese Bibliothek ist kein Secret-Store: Zugriff auf API, Datenbank, Backups, Task-Daten und Transport muss entsprechend abgesichert werden.

Der Agent ersetzt die Datei atomar am Zielpfad und prüft anschließend bei gesetztem Validator die aktive Gesamtkonfiguration mit `nginx -t` oder `sshd -t`. Dabei muss die Zieldatei tatsächlich in die geprüfte Konfiguration eingebunden sein; der Syntaxcheck allein garantiert das nicht. Bei fehlgeschlagener Prüfung oder fehlgeschlagenem Reload stellt der Agent die vorherigen Dateiinhalte und Rechte wieder her. Ein Abbruch des Agenten während der Prüfung oder ein bereits teilweise wirksamer Reload lässt sich dadurch nicht zuverlässig rückgängig machen. SSH-Änderungen zunächst mit separatem Wiederherstellungszugang und einem Testagenten ausrollen. Vorhandene Agenten müssen aktualisiert werden, bevor sie diesen Schritt ausführen können.

Die Datei wird unverändert und ohne Variablenersetzung übertragen. Ein agentenseitiger Änderungs-Diff oder eine Vorschau vor der Ausführung ist noch nicht verfügbar.

## Release-Integrationen und Module

Die Seite `/integrations` bietet den read-only GitHub-Sync und Monitoring-Connectoren. Der GitHub-Sync akzeptiert `owner/repository`, Branch oder Ref und optional einen Zugriffstoken. Tokens werden nur für den laufenden API-Aufruf verwendet und nicht gespeichert. YAML-Bundles werden serverseitig strikt validiert, als lokale Version importiert und mit Quelle, Repository und Ref gekennzeichnet. Ein fehlgeschlagener Abruf erzeugt einen sichtbaren Sync-Status und verändert kein GitHub-Repository.

Monitoring-Connectoren unterstützen einen Prometheus-kompatiblen JSON-Ressourcenendpunkt und Webhook-Ressourcenpayloads. Jeder Sync versucht bis zu drei Mal mit begrenztem Timeout. Ressourcen werden mit Facts und Zeitstempel im Inventar abgelegt. Downtime-Fenster sind manuell über `POST /api/monitoring/downtimes` mit Connector, Ressource, Begründung und künftigem `ends_at` anlegbar; aktive Fenster werden im Inventar ausgewiesen.

Simple-Module benötigen keinen Agent-Rebuild: Sie werden als normale Bibliotheksmodule importiert und rufen das vorhandene `shell`-Primitive mit explizit deklarierten Parametern auf. Beispiel:

```yaml
apiVersion: thetherian/v1
kind: Module
name: service-health
version: 1
params:
  - name: service
    required: true
variants:
  generic:
    steps:
      - module: shell
        with:
          cmd: "systemctl is-active --quiet {{ service }}"
```

Expert-Module werden als signierte, versionierte Agent-Builds behandelt. Ein Build muss reproduzierbar aus einem Container mit festem Go-/Alpine-Tag erfolgen; die resultierende Datei erhält SHA-256-Prüfsumme und Build-ID. Root-Ausführung ist der Standard für Agent-Tasks und muss durch Agent-Zuordnung, mTLS, Administrator-Audit und minimale Runbook-Definitionen eingeschränkt werden. Geheimnisse gehören nicht in YAML, Modulparameter, Task-Logs oder Exporte; für externe Dienste sind ausschließlich die geschützten Notification-Konfigurationen vorgesehen.

Für Backups den Server kontrolliert stoppen oder SQLite mit WAL-sicherem Backup-Verfahren sichern. Datenbank, `-wal`/`-shm`-Zustand, `/data/pki`, `/data/webtls` und `audit/` gemeinsam aufbewahren. Einen Restore immer zunächst in einer frischen Instanz mit `make release-check` und Migrationen prüfen. Zertifikatsrotation erfolgt nach den bestehenden `pki-init -renew-server`- und `webtls-renew`-Verfahren; alte CA oder Schlüssel werden nicht überschrieben, bevor ein geprüftes Backup vorliegt.

## Anforderungsabgleich

Stand: 2026-11-02. Diese Matrix trennt implementierte Funktionen von vorbereiteten Datenmodellen und Zielbild-Dokumentation.

| Anforderung | Status | Aktueller Stand |
| --- | --- | --- |
| Go-Backend und Go-Agent | Erfüllt | `cmd/server` und `cmd/agent` sind in Go implementiert. |
| SQLite als primäre Datenbank | Erfüllt | Migrationen, Foreign Keys, WAL und persistentes `/data` sind vorhanden. |
| Docker/Compose | Erfüllt | Multi-Stage-Build, Compose-Deployment und persistente Volumes sind vorhanden. |
| Agent-Deployment per Installer | Teilweise | Der Ein-Befehl-Bootstrap nutzt Pinning, CA-Prüfung und einmalige Tokens; unabhängige Artefaktprüfung und Betriebsverfahren bleiben erforderlich. |
| mTLS zwischen Agent und Server | Teilweise | Der Agent-Port verlangt Client-Zertifikate; Enrollment läuft separat über HTTPS und einmalige Tokens. Zertifikats- und CA-Lifecycle benötigen betriebliche Verfahren. |
| Polling und persistente Agent-Verbindung | Teilweise | Heartbeat und Task-Requests laufen per HTTPS-Polling; WebSocket/Long-lived Session ist nicht implementiert. |
| Agent-Freigabe, Ablehnung, Offline-Status | Erfüllt | Pending-Approval, Statusanzeige, Löschen, Timeout und Upgrades sind vorhanden. |
| Gruppen und Agentenzuordnung | Erfüllt | Gruppen, Zuordnungen und Verwaltungsoberfläche sind vorhanden. |
| Lokale Playbooks | Erfüllt | YAML-Speicherung, CRUD, Archivierung, Hashes und Versionen/Restore sind vorhanden. |
| Playbook-Validierung vor Queueing | Erfüllt | YAML, unterstützte Module, Variablen und Ziele werden serverseitig vor Task-Erzeugung geprüft. |
| Ansible-nahe Playbook-Engine | Teilweise | 65 Registry-Einträge für `ansible.builtin` (native Umsetzung inkl. `hostname`, `script`, `sysvinit`, `apt_key`, `rpm_key`, `deb822_repository`, `debconf`, `dpkg_selections`, `iptables`, `subversion`, `assemble`, `include_vars`, `service_facts`, `package_facts`, `dnf5`), Variablen, `when`, `loop`/`with_items`, `block`/`rescue`/`always`, Handler/`notify`, `changed_when`/`failed_when`, `ignore_errors`, `register`, `setup`/Facts laufen. Abgelehnt werden `include_*`/`import_*`, Collection-Module und controller-seitige Module. Bewusst abgelehnt mit Begründung: `fetch`, `add_host`, `group_by`, `expect`, `apt_rpm`, `validate_argument_spec`, `async_status`. Nicht in Ansible 8: `mount_facts`. |
| GitHub-Playbooks | Erfüllt | Read-only-Sync über die GitHub-Contents-API mit optionalem Token, striktem Bundle-Import, Sync-Historie und Fehlerstatus. |
| Live-Ansicht und Task-Logging | Erfüllt | Logs werden gespeichert und per HTTP-Polling live angezeigt; kein WebSocket. |
| PDF-Export | Erfüllt | Mehrseitige PDF-Auditberichte und Metadaten werden erzeugt. |
| PDF-/Audit-Rotation | Einschränkung | Audit-Daten werden mit dem Datenbank-/Backup-Lifecycle aufbewahrt; automatische Cleanup-Worker sind nicht Teil von 1.0. |
| Monitoring-Connectoren | Erfüllt | Prometheus-kompatibler JSON-Connector und Webhook-Connector mit Retry und Fact-Abgleich. |
| Manuelle Monitoring-Downtime | Erfüllt | Downtime-Fenster können angelegt, angezeigt und entfernt werden. |
| Monitoring-Inventar-Abgleich | Erfüllt | Connector-Ressourcen werden mit Typ, Facts und letzter Sichtung im Inventar gespeichert. |

### Priorisierte nächste Schritte

1. Für einen öffentlichen Betrieb die CI-Workflow-Ausführung und den Tag `v1.0.0` veröffentlichen.
2. Audit-Cleanup mit konfigurierbarer Aufbewahrung als Folgefunktion ergänzen.