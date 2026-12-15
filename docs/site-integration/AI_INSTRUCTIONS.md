# Инструкция для ИИ-ассистента: интеграция сайта kubvisa.kz с CRM КУБ

Ты пишешь серверную часть сайта kubvisa.kz, которая обменивается данными с CRM КУБ. Точный контракт API — в `openapi.yaml`, человеческое описание — в `README.md`. Этот файл — сжатые правила и порядок работы. Если что-то здесь расходится с `openapi.yaml`, верен `openapi.yaml`.

## Контекст

- CRM — источник правды по клиентам, заявкам (лидам), визовым услугам (сделкам) и ответам сотрудников. Сайт в CRM только создаёт заявки и обращения и добавляет сообщения клиента. Больше ничего в CRM не меняет.
- Базовый адрес: `https://api.kubcrm.kz/site/v1`. Авторизация: `Authorization: Bearer <SITE_CRM_API_KEY>`.
- Секреты храни в переменных окружения сервера сайта:
  - `CRM_BASE_URL` — базовый адрес API;
  - `CRM_API_KEY` — ключ доступа;
  - `CRM_WEBHOOK_SECRET` — секрет подписи вебхуков.
- Никогда не отправляй запросы к CRM из браузера и не отдавай ключ на фронтенд.
- Тестовой CRM нет: любые запросы создают реальные записи. В автотестах мокай CRM. Не запускай нагрузочные тесты против CRM.

## Сущности и соответствие

| Сайт | CRM | Поле |
|---|---|---|
| аккаунт личного кабинета | карточка клиента | `contact_id` (int) |
| заявка с формы | лид | `lead_id` (int) |
| визовая услуга | сделка | `case_id` (int) |
| обращение | обращение с сайта | `ticket_id` (int), свой номер — `site_ticket_id` (string) |

Храни у себя:

- `crm_contact_id` в аккаунте;
- `crm_lead_id` в заявке;
- `crm_ticket_id` в обращении;
- `last_event_id` (строка `evt_N`) в отдельной настройке;
- таблицу обработанных `event_id`.

## Обязательные правила

1. **Телефон** всегда отправляй как `+7XXXXXXXXXX`. Номер с 8 приводи к +7 сам.
2. **Время** отправляй в ISO 8601 с часовым поясом (`2026-12-06T14:20:00+05:00`). Ответы разбирай стандартным парсером ISO 8601: может прийти `Z`, `+00:00` или доли секунды.
3. **Заявка** — один запрос `POST /leads`. Не делай «сначала поиск, потом создание».
   - Заголовок `Idempotency-Key` обязателен. В нём — постоянный номер заявки на сайте: UUID, сгенерированный один раз при сохранении заявки.
   - Повторяй запрос с тем же ключом и **теми же данными**. Не меняй тело заявки между повторами, иначе CRM ответит 409.
4. **Анкета клиента** — тот же `POST /leads` с `contact.profile` (поля — в README, раздел 4.1). Ответ придёт с `contact_id: null` и `contact_status: "pending_approval"`: карточка появится после проверки анкеты сотрудником, сайт узнает `contact_id` из события `anketa.approved`.
5. **Поиск карточки** `POST /contacts/lookup` вызывай **только после подтверждения телефона кодом**. Никогда — для неподтверждённого номера и не из публичной части сайта.
   - `found` → сохрани `contact_id` в аккаунте.
   - `not_found` → аккаунт пока без карточки. Карточка появится с первой заявкой; после ответа `POST /leads` сохрани `contact_id` в аккаунте, если заявку отправил вошедший пользователь.
   - `mismatch` → покажи «Обратитесь в офис», `contact_id` нет.
6. **Услуги и обращения** доступны только по карточке, известной сайту: созданной или найденной через `POST /leads` или найденной через `lookup`. По чужому номеру CRM отвечает `404 contact_not_found`. Показывай пользователю только данные его `crm_contact_id`.
7. **Справочники** `GET /dictionaries` кэшируй на сутки. Для филиала храни `id`: код (`shymkent`) строится из названия и меняется при переименовании. `lead.branch` принимает и `id`, и код.
8. **Обращение**: `POST /tickets` с `site_ticket_id` = постоянный номер обращения на сайте. Повтор с тем же номером безопасен. Сообщение клиента: `POST /tickets/{ticket_id}/messages`, заголовок `Idempotency-Key` = номер сообщения на сайте.
9. **Ошибки и повторы:**
   - `400`, `401`, `404`, `409`, `422` — не повторять. Записать в журнал и уведомить команду. Для 422 в журнал пиши `fields`.
   - `429` — повторить через `Retry-After` секунд.
   - `5xx`, таймаут (10 с), сетевая ошибка — повторы через 1 мин, 5 мин, 15 мин, 1 ч, 6 ч, 24 ч. Делай их очередью задач (cron, queue worker), не в веб-запросе пользователя.
   - Пока CRM недоступна, заявка хранится на сайте и дублируется менеджеру филиала (Telegram или почта). Это делает сайт.
10. **Персональные данные:** не пиши в журналы ИИН целиком (маскируй: `9001******23`), ключи, секреты, полные тела запросов с ИИН.

## Вебхук `POST /api/crm/webhook`

Алгоритм обработчика:

1. Прочитай **сырое тело** запроса как байты, до разбора JSON.
2. Возьми `X-Timestamp`. Если отличается от текущего времени больше чем на 300 секунд → ответ `401`.
3. Посчитай `expected = "sha256=" + hex(HMAC_SHA256(CRM_WEBHOOK_SECRET, X-Timestamp + "." + rawBody))`.
4. Сравни с `X-Signature` **постоянным по времени сравнением**. Не совпало → ответ `401`.
5. Разбери JSON. Если `event_id` уже обработан → ответ `200`, ничего не делать.
6. Сохрани событие в очередь или таблицу и ответь `200` (уложись в 5 секунд). Обработку делай в фоне.
7. Обработка по `type`:
   - `ping` — ничего.
   - `case.created`, `case.stage_changed`:
     - найди аккаунт по `contact_id` и upsert услуги по `case_id` (`lead_id`, `country`, `visa_type`, `stage.code`, `stage.name`, `stage.is_final`, `updated_at`); в логике опирайся на `stage.code` (список — `case_stages` в справочнике), показывай `stage.name`;
     - **не затирай** запись, если у сохранённой `occurred_at` новее: события могут прийти не по порядку.
   - `lead.status_changed` — upsert заявки по `lead_id` (`status.code`, `status.name`, `status.is_final`, `case_id`), с той же проверкой `occurred_at`. Статусы — `lead_statuses` в справочнике.
   - `ticket.replied` — добавь `message` в обращение `ticket_id` (дедуп по `message.id`), выставь `status`, уведоми клиента.
   - `ticket.status_changed` — выставь `status`, если событие новее сохранённого.
   - `anketa.approved` — анкету проверили в CRM: найди заявку по `lead_id` и запиши `contact_id` в аккаунт клиента.
   - `anketa.rejected` — анкету отклонили: карточки нет, `contact_id` не придёт; покажи клиенту, что с ним свяжется менеджер.
   - Неизвестный `type` — игнорируй с кодом `200`.
8. Отметь `event_id` как обработанный.

Запасной путь и догонялка после простоя: раз в 5 минут вызывай `GET /events?after=<last_event_id>&limit=100`. Пока `has_more = true`, запрашивай снова. Каждое событие обработай тем же кодом, что и вебхук (дедуп по `event_id`), затем сохрани `last_event_id`. Вебхук и опрос можно включить одновременно — дедуп по `event_id` защищает от двойной обработки.

### Пример проверки подписи — Node.js (Express)

```js
import crypto from "node:crypto";
import express from "express";

const app = express();
app.post("/api/crm/webhook", express.raw({ type: "application/json" }), (req, res) => {
  const ts = req.get("X-Timestamp") || "";
  const sig = req.get("X-Signature") || "";
  if (!/^\d+$/.test(ts) || Math.abs(Date.now() / 1000 - Number(ts)) > 300) return res.sendStatus(401);
  const expected = "sha256=" + crypto
    .createHmac("sha256", process.env.CRM_WEBHOOK_SECRET)
    .update(ts + ".")
    .update(req.body) // Buffer — сырое тело
    .digest("hex");
  const a = Buffer.from(sig), b = Buffer.from(expected);
  if (a.length !== b.length || !crypto.timingSafeEqual(a, b)) return res.sendStatus(401);
  const event = JSON.parse(req.body.toString("utf8"));
  enqueueCrmEvent(event); // дедуп по event.event_id и обработка — в фоне
  res.sendStatus(200);
});
```

### Пример проверки подписи — PHP (Laravel)

```php
public function webhook(Request $request)
{
    $ts  = (string) $request->header('X-Timestamp', '');
    $sig = (string) $request->header('X-Signature', '');
    $raw = $request->getContent(); // сырое тело
    if (!ctype_digit($ts) || abs(time() - (int) $ts) > 300) {
        return response('', 401);
    }
    $expected = 'sha256=' . hash_hmac('sha256', $ts . '.' . $raw, config('services.crm.webhook_secret'));
    if (!hash_equals($expected, $sig)) {
        return response('', 401);
    }
    $event = json_decode($raw, true);
    ProcessCrmEvent::dispatch($event); // дедуп по $event['event_id'] — в задаче
    return response('', 200);
}
```

### Пример проверки подписи — Python

```python
import hmac, hashlib, time

def verify(raw_body: bytes, ts: str, sig: str, secret: str) -> bool:
    if not ts.isdigit() or abs(time.time() - int(ts)) > 300:
        return False
    expected = "sha256=" + hmac.new(secret.encode(), ts.encode() + b"." + raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, sig)
```

## Пример клиента CRM (псевдокод)

```ts
async function crm<T>(method: string, path: string, body?: unknown, headers: Record<string, string> = {}): Promise<T> {
  const res = await fetch(process.env.CRM_BASE_URL + path, {
    method,
    headers: { "Authorization": `Bearer ${process.env.CRM_API_KEY}`, "Content-Type": "application/json", ...headers },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(10_000),
  });
  const data = await res.json().catch(() => null);
  if (res.ok) return data as T;
  // data = { error, message, fields? }
  const retryable = res.status === 429 || res.status >= 500;
  throw new CrmError(res.status, data?.error, data?.message, data?.fields, retryable, res.headers.get("Retry-After"));
}

// Заявка: вызывается из очереди, повторы — по расписанию 1м,5м,15м,1ч,6ч,24ч при retryable
async function sendLead(app: SiteApplication) {
  const r = await crm<{ contact_id: number; lead_id: number; contact_created: boolean; possible_duplicate: boolean }>(
    "POST", "/leads", buildLeadBody(app), { "Idempotency-Key": app.uuid });
  await saveCrmIds(app.id, r.lead_id, r.contact_id);
}
```

## Чек-лист готовности

- [ ] Ключ и секрет — в переменных окружения, не в репозитории.
- [ ] `POST /leads` — из очереди, с постоянным `Idempotency-Key`, тело не меняется между повторами.
- [ ] Повторы по расписанию только для `429`, `5xx` и таймаутов.
- [ ] `lookup` — только после подтверждения телефона кодом.
- [ ] Кабинет показывает услуги и обращения только своего `crm_contact_id`.
- [ ] Вебхук: сырое тело, проверка подписи и времени, ответ `200` до обработки, дедуп по `event_id`, защита от устаревших событий по `occurred_at`.
- [ ] Опрос `GET /events` по расписанию с сохранением `last_event_id`.
- [ ] Справочники кэшируются, филиал хранится по `id`.
- [ ] В журналах нет ИИН целиком, ключей и секретов.
- [ ] Прогнаны сценарии из раздела 9 `README.md` (на телефонах, согласованных с командой CRM).
