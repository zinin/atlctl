# Дизайн: поддержка пространств Confluence Data Center (`atlctl wiki space ...`)

Дата: 2026-12-06  
Ветка: `feature/wiki-spaces`

## 1. Цель и мотивация

Добавить в `atlctl` группу команд `atlctl wiki space ...` для просмотра, создания и обновления пространств (spaces) Confluence Data Center.

Зачем это нужно:
- Кодинговым агентам и пользователям нужен безопасный, структурированный доступ к списку пространств и их карточкам (`list`, `get`) — пригодный для добавления в allow-списки хостов (Claude Code, Antigravity, Codex CLI, OpenCode v2).
- При создании нового пространства (`create`) нужно сразу получать `homepage.id`, чтобы без лишних запросов передавать его в `atlctl wiki page create --parent <id>`.
- При изменении метаданных пространства (`update`) нужны стандартные гарантии `atlctl`: блокировка при `read_only`, превью с diff без `--yes` (exit `10`), no-op без лишнего `PUT`, запись в аудит-журнал `journal.jsonl` без секретов и описаний.

## 2. Цели, не-цели и анти-цели

### Цели
- Реализовать 4 подкоманды: `atlctl wiki space list`, `atlctl wiki space get`, `atlctl wiki space create`, `atlctl wiki space update`.
- Обеспечить совместимость со всеми актуальными версиями Confluence Data Center (включая 7.19 / 8.5 LTS и 8.8+ / 9.x).
- Поддержать личные пространства с `~` (например, `~jdoe`, `~j.doe`) в `list`, `get`, `update`.
- Поддержать выбор профиля по URL пространства (правило 2) наряду с голыми ключами пространств.
- Сохранить все архитектурные границы, формат вывода (`schema_version: 1`, `snake_case`, `[]` вместо `null`), коды выхода (`0..8, 10`) и модель безопасности `internal/safety`.
- Обновить документацию, скиллы, рецепты прав всех четырёх агентских хостов и покрыть всё тестами.

### Не-цели (решение пользователя)
- **Без `archive` и `restore`:** соответствующие REST-эндпоинты (`PUT /rest/api/space/{key}/archive` и `/restore`) появились в Confluence DC только с версии 8.8; в рамках этой задачи не добавляются.
- **Без `delete`:** `DELETE /rest/api/space/{key}` необратимо удаляет всё пространство без корзины (через асинхронный `longtask` `202 Accepted`), что расходится с моделью удалений в `atlctl`; удаление пространств остаётся в веб-интерфейсе Confluence.
- **Без управления правами доступа (permissions) и метками (labels) пространств:** в `get` метки читаются (`metadata.labels`), но команд их изменения в этой задаче нет.

### Анти-цели
- Не ломать JSON-схему `wiki page get` — существующий `confluence.Space{Key, Name}` внутри `Page` остаётся без изменений.
- Не ослаблять валидацию целей страниц в `ParseConfluenceTarget` (голые слова вроде `DEV` по-прежнему должны отклоняться в `wiki page ...`).
- Не затирать описание пространства при `PUT /rest/api/space/{key}` без `--description` и не отправлять `"description": null` (из-за известного бага Confluence DC `spacedescid IS NULL`).
- Не допускать утечки токенов и текстов описаний в `journal.jsonl`, `--debug`, stdout/stderr при ошибках.
- Не добавлять приватные/реальные данные в фикстуры и тесты.

## 3. Ограничения

- **Слои (`AGENTS.md`):**
  - `internal/confluence` — чистый доменный пакет; не знает о флагах CLI, не печатает в stdout/stderr.
  - `internal/cli` — единственный слой для Cobra-команд, флагов, резолва профиля, форматирования и `safety.ExecuteWrite`.
  - `internal/output` — без импортов других `internal/*`.
  - `internal/httpx` — единственный HTTP-транспорт (origin-locked Bearer PAT, ретраи только для GET/HEAD, никогда для POST/PUT).
- **Только Confluence Data Center REST API:** `/rest/api/space`, `/rest/api/space/_private`, `/rest/api/space/{spaceKey}`, `/rest/api/content/{id}`.
- **Безопасность записи:** при `read_only: true` — немедленный отказ с exit `5` до любых сетевых чтений превью и до самого превью; без `--yes` — ноль мутирующих POST/PUT и exit `10`; при `--yes` — запись в `journal.jsonl` без текстов описаний и секретов.

## 4. Рассмотренные подходы

### Подход A — Минимальный (только ключи и `PAGE_ID`)
- `wiki space get/update` принимают только сырой ключ (`DEV`, `~user`); профиль резолвится только через `--profile`, CWD или `default_profile`.
- `--homepage` принимает только числовой `PAGE_ID`.
- `internal/profile` не изменяется.
- **Компромисс:** минимальный объём правок, но нарушается правило `atlctl` «передай URL целиком — профиль определится сам» (ссылки `/display/DEV` или `/spaces/DEV/overview` будут отклоняться).

### Подход B — Нативная интеграция с `internal/profile` *(выбран пользователем)*
- Добавить отдельный парсер `ParseConfluenceSpaceTarget` в `internal/profile/target.go`, принимающий как ключ пространства (`DEV`, `~user`), так и URL пространства (`<base>/display/<KEY>`, `<base>/spaces/<KEY>[/overview]`, `<base>/spaces/viewspace.action?key=<KEY>`, `<base>/rest/api/space/<KEY>`). Это даёт автоматический выбор профиля по URL и алиасам (правило 2).
- В `wiki space update --homepage` принимать стандартную цель страницы (`PAGE_ID`, `SPACE:Title` или URL) через существующий `ParseConfluenceTarget` с проверкой совпадения инстанса Confluence (exit `3` при расхождении), типа `page` и принадлежности этому пространству.
- В `internal/confluence/space.go` — отдельные типы `SpaceSummary`, `SpaceDetails`, `SpaceHomepage` (не меняя `Space` внутри `Page`) и явная обработка особенностей Confluence DC (`homepage` после `POST`, сохранение `description.plain` при `PUT`).
- **Компромисс:** немного больше кода и тестов в `internal/profile`, зато полное единообразие со всеми остальными командами `atlctl`.

### Отклонённый вариант — расширение `ParseConfluenceTarget`
Объединение парсинга ключей пространств в `ParseConfluenceTarget` отклонено, так как принятие голых ключей (`DEV`) ослабило бы строгую валидацию целей страниц в `wiki page ...`. Выделение `ParseConfluenceSpaceTarget` сохраняет строгую проверку страниц и не конфликтует по URL-шаблонам.

## 5. Детальный дизайн

### 5.1. Парсинг целей пространств (`internal/profile/target.go`)

*(Детали реализации URL-шаблонов и `profile resolve` — наше архитектурное решение в рамках выбранного подхода B.)*

Добавить тип и функцию:

```go
// ConfluenceSpaceTarget holds a parsed Confluence space key and optional source URL.
type ConfluenceSpaceTarget struct {
	SpaceKey string
	RawURL   string
}

func ParseConfluenceSpaceTarget(raw string) (ConfluenceSpaceTarget, error)
```

Поддерживаемые форматы `raw` (после `strings.TrimSpace`):
1. **URL (`http://` или `https://` с непустым хостом, с опциональным context path вроде `/confluence` и опциональным хвостовым `/`):**
   - `<base>/spaces/viewspace.action?key=<KEY>` (из query-параметра `key`);
   - `<base>/display/<KEY>` (строго один сегмент после `display` — URL страницы `/display/<KEY>/<Title>` **отклоняется**);
   - `<base>/spaces/<KEY>` или `<base>/spaces/<KEY>/overview` (URL страницы `/spaces/<KEY>/pages/<ID>` **отклоняется**);
   - `<base>/rest/api/space/<KEY>` (строго один сегмент после `space`).
   Для сегментов пути применяется `url.PathUnescape`.
2. **Голый ключ пространства:** `DEV`, `ds`, `~jdoe`, `~j.doe`, `~user@corp.local`.

Валидация существующего ключа (`isValidExistingSpaceKey`, для `get`/`update`):
- длина от 1 до 255 байт;
- не равен `.`, `..`, `~`;
- не содержит пробелов, управляющих символов, `/`, `\`, `?`, `#`, `:`, `[`, `]`.
(Запрет `:` в частности сразу отсекает ошибочную передачу `SPACE:Title` или битых URL вида `http:/host/...`.)

При ошибке парсинга: `output.NewError(output.ExitUsage, "invalid_confluence_space_target", ...)` с подсказкой по поддерживаемым форматам.

**Интеграция с `atlctl profile resolve [TARGET]` (`internal/cli/profile.go`):**
- Так как URL-шаблоны `ParseConfluenceSpaceTarget` полностью не пересекаются с `ParseConfluenceTarget`:
  - при автоопределении продукта (`--product ""`) и переданном URL (`strings.Contains(target, "://")`), если `ParseJiraTarget` и `ParseConfluenceTarget` не подошли, пробовать `ParseConfluenceSpaceTarget(target)` -> `ProductConfluence` + `TargetURL`;
  - при явном `--product confluence` / `wiki` также пробовать `ParseConfluenceSpaceTarget(target)` как fallback (и для URL, и для голых ключей пространств).

### 5.2. Доменный слой Confluence (`internal/confluence/`)

#### Типы (`internal/confluence/types.go`)
Существующий `Space{Key, Name}` не меняется (используется внутри `Page`). Добавляются:

```go
// SpaceHomepage represents a Confluence space's designated homepage reference.
type SpaceHomepage struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// SpaceSummary represents one Confluence space entry from GET /rest/api/space.
type SpaceSummary struct {
	ID       int64          `json:"id,omitempty"`
	Key      string         `json:"key"`
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Status   string         `json:"status"`
	Homepage *SpaceHomepage `json:"homepage"`
	URL      string         `json:"url"`
}

// SpaceDetails represents a Confluence space card from GET/POST/PUT /rest/api/space/{key}.
type SpaceDetails struct {
	ID          int64          `json:"id,omitempty"`
	Key         string         `json:"key"`
	Name        string         `json:"name"`
	Type        string         `json:"type"`
	Status      string         `json:"status"`
	Description string         `json:"description"`
	Homepage    *SpaceHomepage `json:"homepage"`
	Labels      []string       `json:"labels"`
	URL         string         `json:"url"`
}
```

*(Наше решение: разделить `SpaceSummary` для `list` и `SpaceDetails` для `get`, чтобы `list` запрашивал лёгкий `expand=homepage,status` и не выдавал в `--json` ложнопустые `description: ""` и `labels: []` для пространств, у которых они на самом деле есть.)*

Инварианты сериализации:
- `Homepage`: `null` в JSON, если отсутствует; `{"id": "...", "title": "..."}` при наличии (`title` с `omitempty`, если ID извлечён из `_expandable.homepage`).
- `Labels` в `SpaceDetails`: всегда инициализируется как `[]string{}` (никогда не `null`).
- `Description`: нормализованный LF (`\r\n` -> `\n`), `""` если пусто.
- `URL`: формируется через `c.http.RewriteToBase(raw.Links.WebUI)`; fallback — `fmt.Sprintf("%s/display/%s", c.http.BaseURL(), url.PathEscape(raw.Key))`.

#### Валидация нового ключа (`internal/confluence/space.go`)
```go
var newSpaceKeyRe = regexp.MustCompile(`^[A-Za-z0-9]{1,255}$`)

func ValidateNewSpaceKey(key string) error
```
Соответствует правилу Confluence DC (`Space.isValidGlobalSpaceKey`): только ASCII-буквы `A-Z`, `a-z` и цифры `0-9`, длина 1..255 (запрещены `~`, `-`, `_`, `.`, пробелы, не-ASCII). При нарушении возвращает `output.NewError(output.ExitUsage, "invalid_space_key", ...)`. Регистр ключа сохраняется без принудительного приведения к верхнему (в DC допустимы ключи в нижнем регистре, например `ds`).

#### Методы клиента (`internal/confluence/space.go`)

1. **`ListSpaces(ctx context.Context, opts ListSpacesOptions) ([]SpaceSummary, bool, error)`**
   - `ListSpacesOptions{Type, Status string; Limit int; All bool}`.
   - Дефолт `Limit = 50`; при `All == true` потолок `maxAllSpaces = 2000`; размер чанка `defaultSpacePage = 50` (в `Client` поле `spacesPageSize` по аналогии с `childrenPageSize` для тестирования пагинации).
   - Эндпоинт: `GET /rest/api/space` с query-параметрами:
     - `limit`, `start`, `expand=homepage,status`;
     - `type` (если не пустой: `global` или `personal`);
     - `status` (если не пустой: `current` или `archived`).
   - Пагинация:
     - Идёт чанками `start += len(page.Results)`, пока `len(out) < maxItems`.
     - Если `len(page.Results) == 0` — немедленный выход (защита от зацикливания).
     - Останавливается, если `len(page.Results) < want && strings.TrimSpace(page.Links.Next) == ""` (учитывает случай, когда сервер Confluence ограничивает размер страницы меньше запрошенного `want`, но возвращает `_links.next`).
     - Если на последней итерации достигнут `maxItems` и в ответе было непустое `_links.next` (или внутри последней страницы остались неиспользованные элементы после отсечения по `maxItems`) — возвращает `more = true`.
   - Возвращает `out` (всегда `[]SpaceSummary{}`, не `nil`), `more`, `err`.

2. **`GetSpace(ctx context.Context, spaceKey string) (*SpaceDetails, error)`**
   - Эндпоинт: `GET /rest/api/space/{url.PathEscape(spaceKey)}?expand=description.plain,homepage,metadata.labels,status`.
   - В Go `url.PathEscape("~jdoe")` сохраняет `~` (unreserved по RFC 3986) и корректно экранирует спецсимволы.
   - Разбирает `id`, `key`, `name`, `type`, `status`, `description.plain.value`, `homepage` (если `homepage.id == ""`, пробует извлечь числовой ID из `_expandable.homepage` вида `.../rest/api/content/<digits>`), `metadata.labels.results[].name`, `_links.webui`.

3. **`CreateSpace(ctx context.Context, key, name, description string, private bool) (*SpaceDetails, error)`**
   - Эндпоинт: `POST /rest/api/space` (если `private == false`) или `POST /rest/api/space/_private` (если `private == true`).
   - Тело запроса:
     ```json
     {
       "key": "DEV",
       "name": "Development",
       "description": {
         "plain": {
           "value": "...",
           "representation": "plain"
         }
       }
     }
     ```
     `description.plain` передаётся всегда (с `value: ""`, если описание не указано), чтобы Confluence DC гарантированно создал сущность `SpaceDescription`.
   - Проверяет, что в ответе непустой `key` (иначе `ExitError`, `invalid_response`).
   - Если в ответе `POST` объект `homepage` не раскрыт (нет `homepage.id` или нет `homepage.title`), делает best-effort дозапрос `c.GetSpace(ctx, parsed.Key)`: при успехе возвращает его, при ошибке — возвращает `parsed` (с fallback ID из `_expandable.homepage`), не срывая уже выполненное создание.

4. **`UpdateSpace(ctx context.Context, key, name, description, homepageID string) (*SpaceDetails, error)`**
   - Эндпоинт: `PUT /rest/api/space/{url.PathEscape(key)}`.
   - Тело запроса всегда содержит `key`, `name` и `description.plain` (с текущим текстом, если описание не менялось, или `""` при очистке — никогда `null`).
   - Поле `"homepage": {"id": homepageID}` включается в payload **только** если `strings.TrimSpace(homepageID) != ""` (т.е. когда homepage действительно меняется; при отсутствии поля Confluence DC сохраняет текущий homepage).
   - Проверяет непустой `key` в ответе (`ExitError`, `invalid_response`). Если в ответе `PUT` не раскрыт `homepage`, при парсинге извлекается ID из `_expandable.homepage`.

### 5.3. Слой CLI (`internal/cli/`)

Новые файлы: `internal/cli/wiki_space.go` и `internal/cli/wiki_space_test.go`.  
Правки в существующих файлах:
- `internal/cli/wiki.go`: зарегистрировать `spaceCmd` в `newWikiCmd(a)` и обновить `Short`/`Long` у `wiki`.
- `internal/cli/root.go`: добавить `"atlctl wiki space list": true` и `"atlctl wiki space get": true` в `outputFlagSupportedCommands`.
- `internal/cli/profile.go`: добавить fallback на `ParseConfluenceSpaceTarget` в `profile resolve`.

Хелперы резолва в `wiki_space.go`:
- `resolveWikiSpace(ctx, rawTarget)` — парсит через `profile.ParseConfluenceSpaceTarget`, резолвит профиль с `TargetURL: target.RawURL`, вызывает `logDebugResolved`, `RequireToken`, создаёт `confluence.Client`.
- `resolveWikiSpaceWithHomepage(ctx, rawSpace, rawHomepage)` — парсит пространство через `ParseConfluenceSpaceTarget` и страницу через `ParseConfluenceTarget`, резолвит `spaceReq` через `Resolver.Resolve` (если пространство задано голым ключом при неоднозначном профиле — возвращает `profile_unresolved`, exit `3`, не угадывая инстанс по URL из `--homepage`, аналогично `ResolvePair` в `wiki page move`). Если у `homepage` указан URL (`hpTarget.RawURL != ""`), дополнительно резолвит `hpReq` и при `res1.InstanceURL != res2.InstanceURL` возвращает `output.NewError(output.ExitConfig, "cross_instance_homepage", ...)` (exit `3`). *(Наше решение: не менять существующий контракт `ResolvePair` в `internal/profile/resolve.go` и не выдавать на `wiki space update` сообщение `cross_instance_move` от `wiki page move`.)* Затем вызывает `logDebugResolved`, `RequireToken`, создаёт `confluence.Client`.

#### Команда 1: `atlctl wiki space list`
- `Use: "list"`, `Args: cobra.NoArgs`
- Флаги:
  - `--type string` (`global|personal`) — невалидное значение -> `ExitUsage` (`invalid_type`);
  - `--status string` (`current|archived`) — невалидное значение -> `ExitUsage` (`invalid_status`);
  - `--limit int` (default `50`) — если явно задан `<= 0` -> `ExitUsage` (`invalid_limit`);
  - `--all bool` (default `false`) — получить все пространства до 2000.
- При `more == true` в stderr: `note: showing first %d spaces; more exist\n`.
- Текстовый вывод:
  ```text
  [work · wiki.example.com]
  KEY    TYPE      STATUS   NAME         HOMEPAGE
  DEV    global    current  Development  123456
  ~jdoe  personal  current  Jane Doe     654321
  total shown: 2
  ```
  (Если пусто: `[<profile> · <host>]\nNo spaces found.\n`. `NAME` обрезается через `output.Truncate(..., 80)`; пустые `TYPE`/`STATUS`/`HOMEPAGE` отображаются как `—`.)
- `--json`:
  ```json
  {
    "schema_version": 1,
    "profile": "work",
    "instance": "https://wiki.example.com",
    "data": {
      "spaces": [
        {
          "id": 1001,
          "key": "DEV",
          "name": "Development",
          "type": "global",
          "status": "current",
          "homepage": {"id": "123456", "title": "Home"},
          "url": "https://wiki.example.com/display/DEV"
        }
      ],
      "truncated": true
    }
  }
  ```
  (`truncated` присутствует только когда `more == true`; `spaces` всегда массив `[]`.)
- `-o FILE`: записывает полный текст или отформатированный JSON-конверт через `w.WriteToFile(...)` (`written: <path> (<bytes> bytes)` в тексте или `{"written": ..., "bytes": ...}` в JSON).

#### Команда 2: `atlctl wiki space get TARGET`
- `Use: "get TARGET"`, `Args: cobra.ExactArgs(1)` (`TARGET`: ключ `DEV`/`~user` или URL пространства).
- Текстовый вывод:
  ```text
  [work · wiki.example.com]
  Space DEV: Development
  Type: global | Status: current
  Homepage: 123456 (Home)
  Labels: engineering, docs
  URL: https://wiki.example.com/display/DEV
  ---
  Plain text space description.
  ```
  (Если `Homepage == nil` -> `Homepage: —`; если есть ID без Title -> `Homepage: 123456`; если нет меток -> `Labels: —`; если описание пустое -> `Description: —` вместо блока `---`.)
- `--json`: `data` — объект `SpaceDetails`.
- `-o FILE`: записывает полный текст или отформатированный JSON-конверт через `w.WriteToFile(...)`.

#### Команда 3: `atlctl wiki space create`
- `Use: "create"`, `Args: cobra.NoArgs`
- Флаги:
  - `--key string` (обязательный; `strings.TrimSpace` + `confluence.ValidateNewSpaceKey` -> `ExitUsage` `invalid_space_key`);
  - `--name string` (обязательный; после `TrimSpace` не пустой -> `ExitUsage` `missing_name`);
  - `--description string` / `--description-file string` (взаимоисключающие, опциональные, через существующий `readTextInput(..., false, "description", a.rt.In)`; проверка `utf8.ValidString` -> `ExitUsage` `invalid_utf8`);
  - `--private bool` (default `false`; вызывает `POST /rest/api/space/_private`).
- Порядок проверок и выполнения:
  1. Валидация флагов (до любых сетевых запросов).
  2. Резолв Confluence-профиля (`resolveWiki(ctx, "")`).
  3. `safety.CheckReadOnly(res.Instance, res.InstanceURL)` -> exit `5` до превью и до `GetSpace`.
  4. Предварительная проверка существования `cc.GetSpace(ctx, key)`:
     - `err == nil` -> `output.NewError(output.ExitConflict, "space_already_exists", fmt.Sprintf("space %s (%s) already exists", existing.Key, existing.Name), "choose a different --key")` (exit `6`, ноль `POST`).
     - `err != nil && output.ExitCodeOf(err) != output.ExitNotFound` -> вернуть `err` (не глотать 401/403/5xx/сеть).
     - 404 -> продолжить к превью.
  5. Вызов `a.executeWrite`:
     - `command`: `"wiki space create"`, `target`: `key`.
     - `op`: `"create space <KEY> (<NAME>)"` (или `"create private space <KEY> (<NAME>)"`).
     - Превью (exit `10`, ноль `POST`):
       - Текст: `Key: ... | Name: ... | Visibility: public|private` + при непустом описании `formatQuotedBody("Description", desc)`.
       - JSON `PreviewData`: `Target: {"key", "name", "private"}`, `Changes: {"key", "name", "private", "description"}`, `Warnings: []string{}`.
     - При `--yes`:
       - `cc.CreateSpace(ctx, key, name, desc, private)`.
       - JSON `result`: `{"key", "name", "type", "private", "homepage", "url"}` (где `homepage` — `*SpaceHomepage` с `id` и `title`, либо `null`).
       - `journal.jsonl` `details` (строго без `description` и секретов!): `{"space_key": created.Key, "private": private, "homepage_id": homepageID}`.
       - Текстовый вывод:
         ```text
         [work · wiki.example.com]
         Created space DEV: Development
         Homepage: 123456 (Home)
         URL: https://wiki.example.com/display/DEV
         ```
         (или `Created private space ...` при `--private`).

#### Команда 4: `atlctl wiki space update TARGET`
- `Use: "update TARGET"`, `Args: cobra.ExactArgs(1)` (`TARGET`: ключ `DEV`/`~user` или URL пространства).
- Флаги:
  - `--name string` (опциональный; если флаг передан и после `TrimSpace` пустой -> `ExitUsage` `invalid_name`);
  - `--description string` / `--description-file string` (взаимоисключающие, опциональные, через `readTextInput(..., false, "description", a.rt.In)`; проверка `utf8.ValidString` -> `ExitUsage` `invalid_utf8`; пустая строка `--description ""` допустима для очистки описания);
  - `--homepage string` (опциональный; цель страницы: `PAGE_ID`, `SPACE:Title` или URL; если флаг передан и пустой -> `ExitUsage` `invalid_homepage`).
- Порядок проверок и выполнения:
  1. Проверка, что задан хотя бы один из `--name`, `--description`/`--description-file`, `--homepage` (иначе `ExitUsage`, `no_updates`).
  2. Валидация переданных флагов.
  3. Резолв профиля (`resolveWikiSpaceWithHomepage` если задан `--homepage`, иначе `resolveWikiSpace`).
  4. `safety.CheckReadOnly(res.Instance, res.InstanceURL)` -> exit `5` до чтений и превью.
  5. Чтение текущего пространства `cur, err := cc.GetSpace(ctx, spaceTarget.SpaceKey)` (404 -> exit `4`).
  6. Если задан `--homepage`:
     - загрузить страницу через `a.fetchWikiPage(ctx, cc, hpTarget, 0)`;
     - проверить `requirePageContent(hpPage)` (должен быть `type == "page"`, иначе `ExitUsage`);
     - проверить принадлежность пространству: `strings.EqualFold(strings.TrimSpace(hpPage.Space.Key), strings.TrimSpace(cur.Key))` — при несовпадении вернуть `output.NewError(output.ExitUsage, "homepage_wrong_space", ...)` (exit `2`).
  7. Проверка на no-op: сравнить `newName == cur.Name`, `newDesc == cur.Description`, `newHomepageID == curHomepageID`:
     - если изменений нет:
       - в `--json`: `safety.WriteResult{Operation: fmt.Sprintf("update space %s (%s)", cur.Key, cur.Name), Target: map[string]any{"key": cur.Key, "name": cur.Name}, Result: map[string]any{"key": cur.Key, "changed": false}, Journal: false}`, exit `0`;
       - в тексте: `[<profile> · <host>]\nNo changes.\n`, exit `0`.
       - Ноль `PUT`-запросов, запись в `journal.jsonl` не создаётся.
  8. Построение превью (exit `10`, ноль `PUT`):
     - `op`: `fmt.Sprintf("update space %s (%s)", cur.Key, cur.Name)`.
     - Текст превью показывает только реально изменившиеся поля:
       - `Name: <old> -> <new>\n`
       - `Homepage: <old> -> <new>\n`
       - для `Description` — `safety.UnifiedDiff("current (description)", "new (description)", cur.Description, newDesc, safety.DefaultDiffMaxLines)` (если diff пустой при отличии, например из-за завершающего перевода строки, показать `(description whitespace/newline change)`).
     - JSON `PreviewData`:
       - `Target`: `{"key": cur.Key, "name": cur.Name}`
       - `Changes`: словарь только с изменёнными полями (`name` / `homepage_id` / `description_diff`, `added_lines`, `removed_lines`).
       - `Warnings`: `[]string{}`.
  9. При `--yes` через `a.executeWrite`:
     - `command`: `"wiki space update"`, `target`: `cur.Key`.
     - `cc.UpdateSpace(ctx, cur.Key, newName, newDesc, changedHomepageID)` (где `changedHomepageID` непустой только если `homepageChanged`).
     - Если в ответе `PUT` `updated.Homepage == nil`, подставить итоговый homepage (`newHomepageID`/`newHomepageTitle`, если непустой) для корректного вывода.
     - JSON `result`: `{"key", "name", "homepage", "url"}`.
     - `journal.jsonl` `details` (строго без текстов описаний!): `{"space_key": updated.Key, "fields": changedFields}` (список имён изменившихся полей: `"name"`, `"description"`, `"homepage"`).
     - Текстовый вывод:
       ```text
       [work · wiki.example.com]
       Updated space DEV: New Name
       Homepage: 789012 (Overview)
       URL: https://wiki.example.com/display/DEV
       ```

### 5.4. Документация, скиллы и рецепты прав

1. `skills/cli/SKILL.md`:
   - Добавить `spaces` в `description` frontmatter.
   - В Quick Recipes -> Read -> Wiki: `wiki space list`, `wiki space get KEY`.
   - В Quick Recipes -> Write -> Wiki: `wiki space create`, `wiki space update`.
2. `skills/cli/references/wiki.md`:
   - Добавить поддерживаемые URL пространств и раздел `Spaces (Read & Write)` с примерами `list`, `get` (включая `~user`), `create` (включая `--private` и использование `homepage.id` в `wiki page create --parent`), `update` (включая `--homepage` и no-op).
3. `skills/cli/references/safety.md`:
   - **Claude Code:** добавить `"Bash(atlctl wiki space list*)"` и `"Bash(atlctl wiki space get *)"` в `allow` (без пробела перед `*` у `list*`, чтобы работало и без аргументов).
   - **Google Antigravity:** добавить `"command(atlctl wiki space list)"` и `"command(atlctl wiki space get)"` в `allow` + упомянуть их в примечании про `-o FILE`.
   - **OpenAI Codex CLI:** добавить `allow` для `["atlctl", "wiki", "space", "list"]` и `["atlctl", "wiki", "space", "get"]`; добавить `prompt` для `["atlctl", "wiki", "space", "create"]` и `["atlctl", "wiki", "space", "update"]` + упомянуть `list`/`get` в примечании про `-o FILE`.
   - **OpenCode v2:** добавить `{ "action": "shell", "resource": "atlctl wiki space list *", "effect": "allow" }` и `{ "action": "shell", "resource": "atlctl wiki space get *", "effect": "allow" }` до финальных `ask`-правил на `--yes`/`-y`/`-o`.
4. `skills/cli/references/output.md`:
   - Добавить `wiki space list` и `wiki space get` в список команд, для которых `-o FILE` пишет весь вывод в файл.
5. `README.md`:
   - Добавить команды `wiki space list`, `wiki space get`, `wiki space create`, `wiki space update` в раздел Confluence (Read & Write).
6. `index.js` и `tests/opencode/plugin.test.mjs`:
   - `index.js` списки подкоманд не хардкодит — правок не требует.
   - `tests/opencode/plugin.test.mjs` валидирует JSON-блок OpenCode v2 из `safety.md` — прогон `node --test tests/opencode/plugin.test.mjs` подтвердит валидность обновлённого рецепта.

### 5.5. Тестирование и проверки

Все фикстуры и моки — строго синтетические (`DEV`, `~jdoe`, `https://wiki.example.com`, `123456`).

1. `internal/profile/target_test.go`:
   - `ParseConfluenceSpaceTarget`: глобальные и личные ключи (`DEV`, `ds`, `~jdoe`, `~j.doe`, `~user@corp.local`), URL с/без context path (`/display/DEV`, `/display/~jdoe/`, `/spaces/DEV`, `/spaces/DEV/overview`, `/spaces/viewspace.action?key=DEV`, `/rest/api/space/DEV`), отклонение URL страниц (`/display/DEV/Home`, `/spaces/DEV/pages/123`), `DEV:Home`, пустых, `~`, `.`, `..`, path traversal, неверных схем.
2. `internal/confluence/space_test.go`:
   - `ValidateNewSpaceKey` (границы 1 и 255, `A-Za-z0-9`, запрет `~`, `-`, `_`, `.`, пробелов, кириллицы, >255).
   - `ListSpaces`: фильтры `type`/`status`, пагинация по чанкам (включая серверный чанк меньше `want` при непустом `_links.next`), `--limit`, `--all`, `more=true`, пустой список (не `nil`).
   - `GetSpace`: личное пространство `~jdoe` (проверка реального URL пути), `description.plain`, `homepage`, `metadata.labels`, fallback из `_expandable.homepage`, URL с context path, 404/401/403/500.
   - `CreateSpace`: `POST /rest/api/space` и `POST /rest/api/space/_private`, payload с `description.plain`, получение `homepage.id` напрямую / через `_expandable.homepage` / через дозапрос `GetSpace` (и устойчивость, если дозапрос вернул ошибку).
   - `UpdateSpace`: всегда передаёт `key`, `name`, `description.plain`; включает `homepage` только при изменении; корректный путь для `~jdoe`.
3. `internal/cli/wiki_space_test.go` (и расширение `profile resolve` тестов):
   - Все 4 команды, все релевантные коды выхода (`0`, `1`, `2`, `4`, `5`, `6`, `7`, `10`).
   - `read_only: true` (exit `5`, 0 HTTP-запросов).
   - Конфликт дубликата ключа в `create` (exit `6`, 0 `POST`) и проброс не-404 ошибок (401/403 -> exit `5`, 500 -> exit `7`).
   - Превью без `--yes` (exit `10`, 0 `POST`/`PUT`, проверка JSON-структуры `preview: true`).
   - No-op в `update` (`No changes.`, exit `0`, 0 `PUT`, нет записи в `journal.jsonl`).
   - `--homepage` из другого пространства (exit `2`), `--homepage` не-страница (exit `2`), кросс-инстансный конфликт URL в `update` (`cross_instance_homepage`, exit `3`), неоднозначный голый ключ + URL в `--homepage` (`profile_unresolved`, exit `3`), выбор профиля по URL пространства (правило 2).
   - Личные пространства `~jdoe` в `list`, `get`, `update`.
   - `--json` envelope (`schema_version: 1`, `snake_case`, массивы `[]`), `-o FILE` для `list` и `get` (текст и JSON), отказ `-o` для `create`/`update` (exit `2`).
   - `journal.jsonl` + canary-тест на отсутствие утечек токена и секретного маркера в описании (как при успехе, так и при ошибках HTTP 400/500).
4. Финальные проверки (`AGENTS.md`):
   - `gofmt -l .`
   - `go vet ./...`
   - `golangci-lint run`
   - `go test -race ./...`
   - `CGO_ENABLED=0 go build ./cmd/atlctl`
   - `node --test tests/opencode/plugin.test.mjs`
   - `agy plugin validate .`

## 6. Что остаётся на усмотрение исполнителя

- Внутренняя декомпозиция хелперов парсинга raw JSON в `internal/confluence/space.go` и форматтеров текста в `internal/cli/wiki_space.go`.
- Устройство тестового mock-сервера в `internal/cli/wiki_space_test.go` (отдельный `wikiSpaceTestServer` или расширение существующего).
- Точные формулировки `Short`/`Long`/`Example` у Cobra-команд и текстов подсказок (`hint`) при сохранении указанных кодов ошибок и кодов выхода.
