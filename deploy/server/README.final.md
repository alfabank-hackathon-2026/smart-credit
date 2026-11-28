# Финальный стенд Smart Credit

Первый запуск использует отдельный Compose-проект `smart-credit-final` и каталог `/opt/smart-credit-final`. Внутренний HTTPS-вход слушает `127.0.0.1:8443`, Grafana — `127.0.0.1:3001`. Публичный HTTPS-прокси сервера обслуживает маршрут `/grafana/`; Grafana доступна по [https://212.113.117.16/grafana/](https://212.113.117.16/grafana/). Авторизация Grafana сохранена, регистрация и анонимный доступ выключены. Прямой порт 3001 остаётся закрытым снаружи.

Путь `/grafana/` предусмотрен в `edge.final.conf`, Grafana формирует ссылки с этим префиксом. На работающем сервере отдельный контейнер `smart-credit-final-public-edge-1` направляет основные запросы прямо в `web`, поэтому маршрут также настроен в `shared/public-edge/tls/https.conf`, а WebSocket map — в `shared/public-edge/nginx.conf`. Изменение только внутреннего edge в такой топологии не публикует Grafana. Для другого домена задайте `OBS_GRAFANA_ROOT_URL=https://домен/grafana/` в серверном runtime.env. При обновлении уже установленного сервера перенесите новый `compose.final.yml` в deployer и обновите `shared/edge.final.conf`: bootstrap не перезаписывает существующий shared-файл. Проверьте `nginx -t`, пересоздайте только Grafana и перечитайте конфигурацию edge.

Проверка публичного входа без учётных данных:

```sh
python3 scripts/grafana_public_smoke.py --url https://212.113.117.16/grafana/
```

Если используется существующий самоподписанный сертификат демо, для этой проверки добавьте `--insecure`. Проверяются health, login, JavaScript через подпапку и 401 при запросе списка дашбордов без входа. Настройки подпапки соответствуют [официальному руководству Grafana](https://grafana.com/tutorials/run-grafana-behind-a-proxy/).

## Первый релиз

На сервере нужны Linux, рабочий Docker Engine с Compose 2.24.4 или новее и Buildx, Git, OpenSSL, Python с `tarfile.data_filter` и `flock`. Скрипт проверяет команды и выводит параметры CPU, памяти и диска. Деплой требует минимум 12 ГиБ свободного места до сборки. Для сборки и скачивания образов и модели серверу нужен исходящий интернет. [Установка Docker Engine](https://docs.docker.com/engine/install/)

Из корня локального репозитория запустите команду со своим путём к SSH-ключу. При первом подключении сверьте отпечаток хоста с выданным организаторами.

```sh
bash deploy/server/publish-final.sh root@212.113.117.16 /путь/к/ssh-ключу
```

На чистом Ubuntu или Debian добавьте `--install-docker` перед SSH-адресом. Скрипт установит Docker Engine, Compose и Buildx из официального APT-репозитория Docker и продолжит деплой. [Docker для Ubuntu](https://docs.docker.com/engine/install/ubuntu/) · [Docker для Debian](https://docs.docker.com/engine/install/debian/)

Команда использует одно SSH-соединение для проверки сервера, загрузки и запуска. Она передаёт содержимое текущего коммита `HEAD` через `git archive` и отдельно копирует файлы развёртывания из `deploy/server`. Сервер генерирует пароли в `/opt/smart-credit-final/shared/runtime.env` с правами `0600` и создаёт ключ подписи JWT. После запуска Postgres, Kafka и Ollama скрипт создаёт топики, скачивает `qwen2.5:7b`, применяет миграции четырёх БД, загружает синтетические данные и поднимает приложение с наблюдаемостью. Перед активацией он проверяет готовность контейнеров, наличие модели и вход в кабинет с клиентскими и банковскими учётками.

При первом запуске и перед каждым обновлением скрипт сохраняет четыре БД, ключ подписи, загруженные документы и runtime-конфигурацию. При повторной отправке той же версии успешный релиз пропускается. При ошибке после переключения скрипт возвращает прежние контейнеры. Миграции уже применены к базе, поэтому изменение с несовместимой схемой требует отдельной процедуры. Локальные копии хранятся в `backups/`, журналы релизов — в `deploy-logs/`.

## Автодеплой из GitHub

Workflow [Deploy final server](../../.github/workflows/deploy-final.yml) передаёт архив коммита из `main` на `212.113.117.16`. Сервер использует уже установленные файлы деплоя, сохраняет данные и проверяет HTTPS и демо-входы перед активацией релиза. При изменении серверных файлов обновите их через `publish-final.sh`. GitHub Actions подключается только по SSH. Кабинет и Grafana доступны через SSH-туннель.

1. После первого релиза установите `receive.py` на финальный сервер. Используйте рабочий административный ключ и ранее проверенный ключ хоста.

   ```sh
   ssh -i /путь/к/административному-ключу -o StrictHostKeyChecking=yes root@212.113.117.16 \
     'umask 077; tmp=$(mktemp /opt/smart-credit-final/deployer/receive.py.XXXXXXXX) && cat > "$tmp" && mv -f "$tmp" /opt/smart-credit-final/deployer/receive.py' \
     < deploy/server/receive.py
   ```

2. Создайте отдельную пару SSH-ключей для CI. В `/root/.ssh/authorized_keys` добавьте открытый ключ этой пары с указанными ограничениями.

   ```text
   restrict,command="/usr/bin/python3 /opt/smart-credit-final/deployer/receive.py --final" ssh-ed25519 <публичный-ключ>
   ```

   Создайте окружение GitHub `smart-credit-final` и разрешите деплой только из ветки `main` в настройках `Deployment branches and tags`. Добавьте в это окружение секрет `FINAL_DEPLOY_SSH_KEY` с приватным ключом и переменную `FINAL_DEPLOY_KNOWN_HOSTS` с проверенной записью `known_hosts` для `212.113.117.16`. Для приватного репозитория организации окружения доступны на GitHub Team и Enterprise. [Настройка окружений GitHub](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments)

3. Когда workflow появится в `main`, запустите его вручную из GitHub Actions с ветки `main`. Для обновления проверьте `Deployment status: healthy` и совпадение `Active revision` с коммитом запуска. После успешной проверки добавьте переменную репозитория `FINAL_DEPLOY_ENABLED` со значением `true`, чтобы включить деплой после обновлений `main`.

## Проверка через SSH-туннель

```sh
ssh -i /путь/к/ssh-ключу -o ExitOnForwardFailure=yes -N \
  -L 8443:127.0.0.1:8443 -L 3001:127.0.0.1:3001 root@212.113.117.16
```

Кабинет откроется на [localhost:8443/cabinet](https://localhost:8443/cabinet), Grafana — на [localhost:3001](http://localhost:3001). Кабинет предъявляет локальный сертификат. Публичную часть можно получить с сервера командой ниже и использовать для проверки TLS с `curl`. Для входа возьмите пароль своей демо-роли из `runtime.env` в личной SSH-сессии и передавайте его через согласованный закрытый канал.

```sh
ssh -i /путь/к/ssh-ключу root@212.113.117.16 \
  'cat /opt/smart-credit-final/shared/tls/cert.pem' > smart-credit-local.crt
curl --cacert smart-credit-local.crt -fsS https://localhost:8443/healthz
```

На сервере состояние релиза и контейнеров можно проверить так:

```sh
/opt/smart-credit-final/compose ps
python3 -c 'import json; s=json.load(open("/opt/smart-credit-final/deploy-state.json")); print(s["status"], s.get("active_sha"), s.get("log"))'
```

Для приёмки создайте тестовое сопровождение и войдите клиентом в другом браузере.
Запрос должен появиться в разделе «Сопровождение». Примите назначение под агентом,
подтвердите его рекомендацию или пакет под клиентом и отправьте заявку в банк.
В журнале агента должны появиться 60 условных монет. После выдачи или мотивированного
отказа банка итог по этой заявке должен составить 100. При отзыве сопровождения после
отправки в журнале должны остаться первые 60.

Перед выдачей стенда жюри согласуйте домен или закрытую сеть, установите доверенный TLS-сертификат для выбранного адреса и повторите проверки через этот адрес.
