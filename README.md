# 703070 agent

Кроссплатформенный ИИ-агент для программирования в терминале — аналог Claude Code / Antigravity CLI.
Один статический Go-бинарник, вход по аккаунту 703070, запросы ходят в существующий OpenAI-совместимый
шлюз `https://api.703070.xyz/v1` (модель `auto`, серверный пул ключей).

```text
$ 703070
703070 0.1.0 — your_username
Model: auto via https://api.703070.xyz/v1
703070> создай файл hello.txt с текстом «привет»
[tool] write_file
--- a/hello.txt
+++ b/hello.txt
@@
+привет
Write 7 bytes to hello.txt? [y/N] y
```

## Установка одной командой

Linux / macOS:

```bash
curl -fsSL https://api.703070.xyz/agent/install.sh | sh
```

Windows (PowerShell или cmd):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -c "irm https://api.703070.xyz/agent/install.ps1 | iex"
```

Скрипт определяет ОС/архитектуру, скачивает последний бинарник из GitHub Releases
(`ujujkm337/703070-agent`), проверяет SHA-256 по `checksums.txt`, ставит в
`~/.local/bin` (Linux/macOS) или `%LOCALAPPDATA%\703070\bin` (Windows), добавляет
каталог в PATH и создаёт рядом команду `agent` как алиас.

## Запуск

```bash
703070
```

Первый запуск: CLI показывает короткий код и ссылку, открывает браузер на
`https://api.703070.xyz/agent?code=XXXX-XXXX`. На странице — вход или регистрация
(существующие аккаунты 703070, те же KV/PBKDF2). После подтверждения CLI получает
токен устройства и `sk-703070-…` ключ шлюза, сохраняет их в OS keychain или файлы
`0600` в `~/.config/703070-agent/` (Windows: `%APPDATA%\703070-agent\`) — входить
второй раз не нужно. Без браузера тоже работает: просто введите код на странице.
Если `api.703070.xyz` с вашей сети недоступен (сбросы у провайдера/VPN), CLI при входе сам пробует тот же Worker на `voice-chat-api.kleshnya-dimon.workers.dev` и сохраняет рабочий хост в конфиг.

## Команды

| Команда | Что делает |
|---|---|
| `703070` | Вход при необходимости + интерактивный агент |
| `703070 continue` | Агент с продолжением прошлого разговора |
| `703070 login` | Вход по device-коду |
| `703070 logout` | Выйти, отозвать токен устройства и ключ агента |
| `703070 whoami` | Кто вошёл |
| `703070 update` | Обновить бинарник до последнего релиза (с проверкой checksum) |
| `703070 version` | Версия |
| `703070 doctor` | Проверка конфига, API, git, ключей |
| `703070 config list\|get <k>\|set <k> <v>` | Настройки |
| `703070 publish [--repo NAME] [--owner OWNER] [--private]` | Создать GitHub-репозиторий текущего проекта и запушить |

В агенте: `/help`, `/status`, `/whoami`, `/read <path>`, `/ls [path]`, `/run <cmd>`,
`/git …`, `/history`, `/clear`, `/login`, `/exit`. Обычный текст уходит модели.

## Возможности агента

- Tool-calling цикл: `read_file`, `list_files`, `write_file`, `run_command`,
  `search_files`, `git_status`. Модель сама решает, что читать/менять.
- Перед записью файла показывается **diff**; запись и shell-команды — только с
  подтверждением `y/N`. Опасные команды (`rm -rf /`, `mkfs`, `curl | sh`,
  выключение системы и т.п.) требуют напечатать `YES` и подсвечиваются с причиной.
- Файлы ограничены текущим каталогом, лимиты: чтение 512 KiB, запись 1 MiB,
  вывод команд 30 KiB. Поиск пропускает `.git` и `node_modules`.
- История сессий пишется в `~/.config/703070-agent/sessions.jsonl`,
  `703070 continue` подхватывает прошлый разговор, `/history` показывает последние события.
- Ошибки сети/401/429 переводятся в понятные подсказки в `doctor` и в логе агента.

## Конфигурация

Несекретный конфиг: `~/.config/703070-agent/config.json`
(Windows: `%APPDATA%\703070-agent\config.json`). Переменные окружения:

| Переменная | Смысл |
|---|---|
| `AGENT_API_URL` | база аккаунтов/агента (по умолчанию `https://api.703070.xyz`) |
| `AGENT_LLM_BASE_URL` | OpenAI-совместимая база (по умолчанию `https://api.703070.xyz/v1`) |
| `AGENT_LLM_MODEL` | модель (по умолчанию `auto`) |
| `AGENT_LLM_API_KEY` | свой ключ вместо шлюзового (необязательно) |
| `GITHUB_TOKEN`, `GITHUB_OWNER` | нужны только команде `publish` и обновлению |

## Сборка из исходников

```bash
go test ./...
go build -o 703070 .

# все платформы
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go build -o dist/703070_${t%/*}_${t#*/} .
done
```

Релизы: тег `v*` → GitHub Actions собирает матрицу, публикует бинарники и
`checksums.txt` в GitHub Release.

## Бэкенд

Эндпоинты агента добавлены в существующий Worker `voice-chat-api`
(маршрут `api.703070.xyz/*`, KV `voice-chat-kv`), ничего существующего не изменено:

- `POST /api/agent/device` — создать device-код
- `GET /api/agent/device/:code` — статус подтверждения
- `POST /api/agent/device/:code/poll` — забрать токен устройства (один раз)
- `POST /api/agent/device/:code/approve` — подтвердить код (сессия браузера)
- `GET /api/agent/me`, `POST /api/agent/logout`, `GET /api/agent/key`
- `GET /agent` — страница входа/подтверждения (Paper Swiss)
- `GET /agent/install.sh`, `/agent/install.ps1`, `/agent/install.cmd`, короткий `/i`

Токен устройства и коды живут в KV с TTL, `logout` отзывает токен и шлюзовый ключ.

## Лицензия

MIT — см. [LICENSE](LICENSE).
