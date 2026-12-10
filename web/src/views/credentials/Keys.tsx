import { t as translate } from "../../domain/locale.js";
import { buttonStyles, sharedStyles } from "../ui.js";
import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import type { Me, Page, Project } from "../../domain/context.js";
import { readableError } from "../../domain/context.js";
import {
  keyInput,
  keyState,
  maximumLifetime,
  permissions,
} from "../../domain/credentials.js";
import type { IssuedKey, OwnedKey } from "../../domain/credentials.js";
import type { ApiClient } from "../../transport/api.js";
import { LatestRequest } from "../../application/latest.js";
import { useMutation } from "../../application/useMutation.js";
import {
  ConfirmAction,
  MutationForm,
  MutationNotice,
} from "../SettingsShared.js";
import { ErrorNotice, Empty, aborted, date } from "../shared.js";

/** Owned credentials are account-scoped and do not require project/catalog access. */
export function Keys({
  client,
  me,
  agentAccess = false,
}: {
  client: ApiClient;
  me: Me;
  agentAccess?: boolean;
}) {
  const [items, setItems] = useState<OwnedKey[]>([]);
  const [next, setNext] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [requests] = useState(() => new LatestRequest());
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  }, []);
  async function refresh(after = "") {
    const request = requests.begin();
    setLoading(true);
    setError("");
    try {
      const page = await client.request<Page<OwnedKey>>(
        "/v1/me/tokens",
        undefined,
        request.signal,
        { limit: 100, ...(after ? { after_id: after } : {}) },
      );
      if (request.current()) {
        setItems((current) =>
          after ? [...current, ...page.items] : page.items,
        );
        setNext(page.next_id ?? "");
      }
    } catch (e) {
      if (request.current() && !aborted(e)) setError(readableError(e));
    } finally {
      if (request.current()) setLoading(false);
    }
  }
  useEffect(() => {
    void refresh();
    return () => requests.cancel();
  }, [client, requests]);
  const visibleItems = items.filter(
    (item) => Boolean(item.project_access) === agentAccess,
  );
  return (
    <section className="settings-view px-0 pb-8">
      {agentAccess && (
        <AgentKeyIssue client={client} me={me} onIssued={() => refresh()} />
      )}
      <div className={sharedStyles.heading}>
        <div>
          <h2>{translate(agentAccess ? "Токены агента" : "Личные ключи")}</h2>
          {!agentAccess && (
            <p className="muted text-muted">
              {translate(
                "Ключи и браузерные сессии вашей учётной записи. Доступ к проектам проверяется отдельно.",
              )}
            </p>
          )}
        </div>
        <button
          className={buttonStyles.secondary}
          disabled={loading}
          onClick={() => void refresh()}
        >
          {translate("Обновить список ключей")}
        </button>
      </div>
      {!agentAccess && (
        <div
          className={`
        credential-parent border-t border-line border-b border-line px-0
        py-5 mt-5 max-w-220 mobile:[&_.connection-scope]:grid-cols-[95px_minmax(0,_1fr)]
      `}
        >
          <h2>{translate("Текущее подключение")}</h2>
          <dl className={sharedStyles.connectionScope}>
            <dt>{translate("Идентификатор")}</dt>
            <dd className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
              {me.token_id}
            </dd>
            <dt>{translate("Действует до")}</dt>
            <dd>{date(me.expires_at)}</dd>
          </dl>
          <p className="field-help text-sm text-muted mx-0 mt-2 mb-5 leading-[1.5]">
            {translate(
              "Права и срок ключа ограничены текущей сессией. Выход завершит работу выданных через неё ключей.",
            )}
          </p>
        </div>
      )}
      {!agentAccess && (
        <KeyIssue
          key={me.token_id}
          client={client}
          me={me}
          onIssued={() => refresh()}
          now={now}
          observed={items}
        />
      )}
      <ErrorNotice>{error}</ErrorNotice>
      {!visibleItems.length && !loading && !error && (
        <Empty title={translate("Список пуст")}>
          {translate(
            agentAccess
              ? "Выпустите первый токен агента."
              : "Обновите список или выпустите ограниченный ключ.",
          )}
        </Empty>
      )}
      <div className="owned-keys">
        {visibleItems.map((item) => (
          <KeyRow
            key={item.id}
            item={item}
            currentID={me.token_id}
            client={client}
            onRevoked={() => refresh()}
            now={now}
          />
        ))}
      </div>
      {next && (
        <button
          className={buttonStyles.secondary}
          disabled={loading}
          onClick={() => void refresh(next)}
        >
          {translate("Загрузить ещё ключи")}
        </button>
      )}
    </section>
  );
}

function KeyIssue({
  client,
  me,
  onIssued,
  now,
  observed,
}: {
  client: ApiClient;
  me: Me;
  onIssued: () => Promise<void>;
  now: number;
  observed: OwnedKey[];
}) {
  const [label, setLabel] = useState("");
  const [minutes, setMinutes] = useState("15");
  const [selected, setSelected] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [result, setResult] = useState<IssuedKey | null>(null);
  const action = useMutation(client);
  useEffect(() => {
    if (
      result &&
      (Date.parse(result.token.expires_at) <= now ||
        observed.some(
          (item) => item.id === result.token.id && !!item.revoked_at,
        ))
    ) {
      setResult(null);
      setError("Выданный ключ истёк или был отозван. Результат выпуска скрыт.");
    }
  }, [result, observed, now]);
  const retry = useRef<{
    fingerprint: string;
    body: ReturnType<typeof keyInput>;
  } | null>(null);
  function choose(scope: string, enabled: boolean) {
    setSelected((values) =>
      enabled ? [...values, scope] : values.filter((value) => value !== scope),
    );
  }
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (result) return;
    setError("");
    setResult(null);
    try {
      const fingerprint = JSON.stringify([
        me.token_id,
        label.trim(),
        [...new Set(selected)].sort(),
        minutes,
      ]);
      // An exact uncertain retry recovers a prior receipt even if the remaining parent lifetime has decreased.
      const body =
        retry.current?.fingerprint === fingerprint
          ? retry.current.body
          : keyInput(me, label, selected, minutes);
      retry.current = { fingerprint, body };
      const accepted = await action.run<IssuedKey>(
        "POST",
        "/v1/me/tokens",
        body,
        true,
      );
      if (accepted) {
        setResult(accepted.value);
        setLabel("");
        setSelected([]);
        retry.current = null;
        await onIssued();
      }
    } catch (e) {
      setError(readableError(e));
    }
  }
  const available = maximumLifetime(me.expires_at, now);
  return (
    <>
      <MutationForm
        pending={action.pending || !!result}
        onSubmit={(event) => void submit(event)}
        className={`${sharedStyles.setup} key-issue`}
      >
        <h2>{translate("Выпустить ключ")}</h2>
        {result && (
          <p className="field-help text-sm text-muted mx-0 mt-2 mb-5 leading-[1.5]">
            {translate(
              "Сначала сохраните или отзовите ключ и скройте результат предыдущего выпуска.",
            )}
          </p>
        )}
        <div className={sharedStyles.formGrid}>
          <label>
            {translate("Название ключа")}
            <input
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              required
              autoComplete="off"
              maxLength={120}
              placeholder={translate("Например, локальный сборщик")}
            />
          </label>
          <label>
            {translate("Срок в минутах")}
            <input
              type="number"
              min="1"
              step="1"
              value={minutes}
              onChange={(e) => setMinutes(e.target.value)}
              required
            />
          </label>
        </div>
        <p className="field-help text-sm text-muted mx-0 mt-2 mb-5 leading-[1.5]">
          {translate("Сейчас доступно не более")} {Math.floor(available / 60)}{" "}
          {translate(
            "полных минут. Браузерная сессия ограничивает срок её дочерних ключей; более долгий корневой ключ выдаётся отдельной доверенной процедурой.",
          )}
        </p>
        <fieldset
          className={`
          scope-options border-0 p-0 mx-0 my-5 grid grid-cols-[repeat(2,_minmax(0,_1fr))] [gap:12px_20px]
          min-w-0 [&_legend]:font-medium [&_legend]:text-base [&_legend]:mb-4 [&_input]:mt-1 [&_small]:block
          [&_small]:text-muted [&_small]:text-xs [&_small]:mt-1 [&_.checkbox:has(input:disabled)]:text-muted
          mobile:grid-cols-[1fr]
        `}
        >
          <legend>{translate("Разрешения нового ключа")}</legend>
          {permissions
            .filter((item) => item.id !== "platform:manage" || me.user.operator)
            .map((item) => (
              <label
                className="checkbox [&_input]:[accent-color:var(--color-accent)] [&_input]:w-4 [&_input]:min-h-4 [&_input]:m-0"
                key={item.id}
              >
                <input
                  type="checkbox"
                  checked={selected.includes(item.id)}
                  disabled={!me.scopes.includes(item.id)}
                  onChange={(e) => choose(item.id, e.target.checked)}
                />
                <span>
                  {translate(item.label)}
                  <small className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
                    {item.id}
                    {!me.scopes.includes(item.id)
                      ? translate(" — недоступно родителю")
                      : ""}
                  </small>
                </span>
              </label>
            ))}
        </fieldset>
        <ErrorNotice>{error}</ErrorNotice>
        <MutationNotice action={action} />
        <button
          className={buttonStyles.primary}
          disabled={action.pending || (available < 60 && !retry.current)}
        >
          {translate("Выпустить личный ключ")}
        </button>
      </MutationForm>
      {result && (
        <KeyDisclosure
          value={result}
          close={() => setResult(null)}
          client={client}
          onRevoked={onIssued}
        />
      )}
    </>
  );
}

/** Only this mounted disclosure owns the first response's raw bearer; no storage or automatic clipboard. */
function KeyDisclosure({
  value,
  close,
  client,
  onRevoked,
}: {
  value: IssuedKey;
  close: () => void;
  client: ApiClient;
  onRevoked: () => Promise<void>;
}) {
  const action = useMutation(client);
  const [confirm, setConfirm] = useState(false);
  async function revoke() {
    if (
      await action.run(
        "POST",
        `/v1/me/tokens/${value.token.id}/revoke`,
        {},
        true,
      )
    ) {
      close();
      await onRevoked();
    }
  }
  return (
    <section
      className={`
        secret-disclosure p-6 [border:2px_solid_var(--color-accent)] bg-paper rounded-lg mx-0 my-6 max-w-220
        [&_input]:w-full [&_input]:mt-2 [&_p]:max-w-[70ch] [&_p]:text-sm [&_.small]:text-xs
        [&_.small]:text-muted [&_.small]:wrap-anywhere mobile:p-4
      `}
      aria-label={translate("Результат выпуска ключа")}
    >
      <div className={sharedStyles.heading}>
        <h2>
          {value.secret && value.created
            ? translate("Сохраните ключ сейчас")
            : translate("Ключ создан, секрет недоступен")}
        </h2>
        <button className={buttonStyles.secondary} onClick={close}>
          {translate("Скрыть результат выпуска")}
        </button>
      </div>
      <p className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
        {value.token.id}
      </p>
      {value.secret && value.created ? (
        <>
          <label>
            {translate("Новый API-ключ")}
            <input
              className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere"
              value={value.secret}
              readOnly
              autoComplete="off"
              spellCheck={false}
            />
          </label>
          <p>
            {translate(
              "Скопируйте его в свой менеджер секретов. После закрытия или перехода на другую страницу интерфейс больше не покажет этот секрет.",
            )}
          </p>
        </>
      ) : (
        <p>
          {translate(
            "Сервер подтвердил повтор ранее принятой операции. Исходный секрет не хранится в восстанавливаемом виде. Отзовите этот ключ и выпустите новый, если первый ответ не был сохранён.",
          )}
        </p>
      )}
      <p className="small text-sm">
        {translate("Действует до")} {date(value.token.expires_at)}
        {translate(". Родитель:")}{" "}
        <span className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
          {value.token.parent_id ?? translate("корневой ключ")}
        </span>
        .
      </p>
      <MutationNotice action={action} />
      <button
        className={buttonStyles.dangerOutline}
        disabled={action.pending}
        onClick={() => setConfirm(true)}
      >
        {translate("Отозвать этот выданный ключ")}
      </button>
      {confirm && (
        <ConfirmAction
          title={translate("Отозвать выданный ключ?")}
          pending={action.pending}
          error={action.error}
          label={translate("Отозвать ключ и потомков")}
          onClose={() => setConfirm(false)}
          onConfirm={() => void revoke()}
        >
          <p>
            {translate(
              "Этот ключ и все его дочерние ключи перестанут работать.",
            )}
          </p>
        </ConfirmAction>
      )}
    </section>
  );
}

function KeyRow({
  item,
  currentID,
  client,
  onRevoked,
  now,
}: {
  item: OwnedKey;
  currentID: string;
  client: ApiClient;
  onRevoked: () => Promise<void>;
  now: number;
}) {
  const [confirm, setConfirm] = useState(false);
  const action = useMutation(client);
  const state = keyState(item, now);
  async function revoke() {
    if (await action.run("POST", `/v1/me/tokens/${item.id}/revoke`, {}, true)) {
      setConfirm(false);
      await onRevoked();
    }
  }
  return (
    <article
      className={`
        settings-resource key-row border-b border-line px-0 py-4 [&_.repository-row]:border-0
        [&_.repository-row]:px-0 [&_.repository-row]:py-4 [&_.repository-row_>_div:first-child]:[flex:1]
      `}
      data-key-id={item.id}
    >
      <div className={sharedStyles.heading}>
        <div>
          <h2>{item.label}</h2>
          {item.project_access && (
            <p className="text-sm text-muted">
              {item.project_access === "all"
                ? translate("Все доступные проекты")
                : translate("Выбранные проекты") +
                  " (" +
                  (item.project_ids?.length ?? 0) +
                  ")"}
            </p>
          )}
          <span className="state-chip inline-block text-muted text-xs bg-canvas rounded px-2 py-1 mr-2">
            {item.project_access
              ? translate("MCP-токен")
              : item.kind === "browser"
                ? translate("Браузерная сессия")
                : translate("API-ключ")}
          </span>
          <span className="state-chip inline-block text-muted text-xs bg-canvas rounded px-2 py-1 mr-2">
            {
              {
                active: translate("Действует"),
                expired: translate("Истёк"),
                revoked: translate("Отозван"),
              }[state]
            }
          </span>
          {item.id === currentID && (
            <span className="state-chip inline-block text-muted text-xs bg-canvas rounded px-2 py-1 mr-2">
              {translate("Текущее подключение")}
            </span>
          )}
        </div>
        {!item.revoked_at && (
          <button
            className={buttonStyles.dangerOutline}
            onClick={() => setConfirm(true)}
          >
            {translate("Отозвать ключ")}
          </button>
        )}
      </div>
      <dl className={sharedStyles.connectionScope}>
        <dt>{translate("Идентификатор")}</dt>
        <dd className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
          {item.id}
        </dd>
        <dt>{translate("Родитель")}</dt>
        <dd className="mono font-mono text-xs mobile:text-[16px] wrap-anywhere">
          {item.parent_id ?? translate("Корневой ключ")}
        </dd>
        <dt>{translate("Действует до")}</dt>
        <dd>{date(item.expires_at)}</dd>
        {item.revoked_at && (
          <>
            <dt>{translate("Отозван")}</dt>
            <dd>{date(item.revoked_at)}</dd>
          </>
        )}
      </dl>
      <p className="mono key-scopes font-mono text-xs wrap-anywhere max-w-[90ch]">
        {item.scopes.join(", ")}
      </p>
      {confirm && (
        <ConfirmAction
          title={translate("Отозвать {0}?", item.label)}
          pending={action.pending}
          error={action.error}
          label={translate("Отозвать ключ и потомков")}
          onClose={() => setConfirm(false)}
          onConfirm={() => void revoke()}
        >
          <p>
            {translate("Будут отозваны этот ключ и все его дочерние ключи.")}{" "}
            {item.id === currentID
              ? translate("Текущее подключение завершится.")
              : item.kind === "browser"
                ? translate("Соответствующая браузерная сессия завершится.")
                : translate("Клиенты с этими ключами потеряют доступ.")}
          </p>
        </ConfirmAction>
      )}
    </article>
  );
}

function AgentKeyIssue({
  client,
  me,
  onIssued,
}: {
  client: ApiClient;
  me: Me;
  onIssued: () => Promise<void>;
}) {
  const [mode, setMode] = useState<"all" | "selected">("selected");
  const [projects, setProjects] = useState<Project[]>([]);
  const [loading, setLoading] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [projectSearch, setProjectSearch] = useState("");
  const [loadAttempt, setLoadAttempt] = useState(0);
  const canIssue = me.scopes.includes("credentials:manage");
  const [projectError, setProjectError] = useState("");
  const [projectIds, setProjectIds] = useState<string[]>([]);
  const [selectedScopes, setSelectedScopes] = useState<string[]>(
    me.scopes.includes("capture:read") ? ["capture:read"] : [],
  );
  const [error, setError] = useState("");
  const [secret, setSecret] = useState("");
  const [copied, setCopied] = useState(false);
  const retry = useRef<{ fingerprint: string; id: string } | null>(null);
  const action = useMutation(client);
  const endpoint = location.origin + "/mcp";
  const config = JSON.stringify(
    {
      mcpServers: {
        gitmora: {
          type: "http",
          url: endpoint,
          headers: { Authorization: "Bearer ${GITMORA_MCP_TOKEN}" },
        },
      },
    },
    null,
    2,
  );

  useEffect(() => {
    if (!expanded || mode !== "selected" || !canIssue) return;
    setLoading(true);
    setProjectError("");
    const controller = new AbortController();
    async function readProjects() {
      try {
        const items: Project[] = [];
        let after = "";
        do {
          const page = await client.request<Page<Project>>(
            "/v1/projects",
            undefined,
            controller.signal,
            { limit: 100, ...(after ? { after_id: after } : {}) },
          );
          const next = page.next_id ?? "";
          if (next && next <= after) {
            throw new Error(
              translate("Не удалось продолжить загрузку проектов."),
            );
          }
          items.push(...page.items.filter((item) => item.role));
          after = next;
        } while (after);
        if (!controller.signal.aborted) setProjects(items);
      } catch (e) {
        if (!controller.signal.aborted) setProjectError(readableError(e));
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    }
    void readProjects();
    return () => controller.abort();
  }, [client, expanded, mode, canIssue, loadAttempt]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!(event.currentTarget instanceof HTMLFormElement)) return;
    setError("");
    if (
      mode === "selected" &&
      (projectIds.length < 1 || projectIds.length > 50)
    ) {
      setError(translate("Выберите от 1 до 50 проектов."));
      return;
    }
    if (!selectedScopes.length) {
      setError(translate("Выберите хотя бы одно право чтения."));
      return;
    }
    const form = new FormData(event.currentTarget);
    const scopes = [...selectedScopes];
    if (
      scopes.includes("integration:read") &&
      me.scopes.includes("directory:read")
    ) {
      scopes.push("directory:read");
    }
    const body = {
      label: String(form.get("label") ?? "").trim(),
      ttl_seconds: Number(form.get("period")) * 86400,
      project_access: mode,
      project_ids: mode === "all" ? [] : [...projectIds].sort(),
      scopes: scopes.sort(),
    };
    const fingerprint = JSON.stringify(body);
    if (retry.current?.fingerprint !== fingerprint) {
      retry.current = { fingerprint, id: crypto.randomUUID() };
    }
    const accepted = await action.run<IssuedKey>(
      "POST",
      "/v1/me/tokens",
      {
        ...body,
        request_id: retry.current.id,
      },
      true,
    );
    if (!accepted) return;
    retry.current = null;
    setSecret(accepted.value.secret ?? "");
    setCopied(false);
    if (!accepted.value.secret)
      setError(
        "Токен был выпущен. При необходимости отзовите его и создайте новый.",
      );
    await onIssued();
  }

  return (
    <section
      className="max-w-220 space-y-5 pb-8"
      aria-labelledby="agent-access-title"
    >
      <h1 id="agent-access-title">{translate("Доступ агенту")}</h1>
      <div className={sharedStyles.setup + " grid-cols-1"}>
        <h2>{translate("Подключение MCP")}</h2>
        <p className="text-muted wrap-anywhere">
          <code>{endpoint}</code> · Streamable HTTP
        </p>
        <div className="flex flex-wrap gap-2">
          <a className={buttonStyles.text} href="/ai.md">
            {translate("Инструкция для агента · ai.md")}
          </a>
          <a
            className={buttonStyles.text}
            href="/skills/gitmora/SKILL.md"
            download="SKILL.md"
          >
            {translate("Скачать SKILL.md")}
          </a>
        </div>
        <details className="mt-4">
          <summary>{translate("Конфигурация Claude Code")}</summary>
          <p className="text-muted wrap-anywhere">
            {translate(
              "Добавьте запись в .mcp.json и задайте GITMORA_MCP_TOKEN в окружении клиента.",
            )}
          </p>
          <pre className="whitespace-pre-wrap wrap-anywhere p-3">{config}</pre>
        </details>
      </div>
      {canIssue && (
        <details
          className={sharedStyles.setup + " grid-cols-1"}
          onToggle={(event) => setExpanded(event.currentTarget.open)}
        >
          <summary>{translate("Выпустить токен")}</summary>
          <MutationForm
            pending={action.pending || !!secret}
            onSubmit={(event) => void submit(event)}
            className="mt-4 [&_label.checkbox]:min-h-9"
          >
            <div className={sharedStyles.formGrid}>
              <label>
                {translate("Название")}
                <input
                  name="label"
                  required
                  maxLength={120}
                  autoComplete="off"
                />
              </label>
              <label>
                {translate("Срок действия в днях")}
                <input
                  name="period"
                  type="number"
                  min={1}
                  max={365}
                  step={1}
                  defaultValue={30}
                  inputMode="numeric"
                  required
                  aria-describedby="gitmora-agent-period"
                />
                <small id="gitmora-agent-period">
                  {translate("От 1 до 365 дней")}
                </small>
              </label>
            </div>
            <fieldset className="mt-4 min-w-0">
              <legend>{translate("Доступ к проектам")}</legend>
              <label className="checkbox">
                <input
                  type="radio"
                  name="agent-projects"
                  className="size-4! min-w-4! shrink-0!"
                  checked={mode === "selected"}
                  onChange={() => setMode("selected")}
                />
                {translate("Выбранные проекты")}
              </label>
              <label className="checkbox">
                <input
                  type="radio"
                  name="agent-projects"
                  className="size-4! min-w-4! shrink-0!"
                  checked={mode === "all"}
                  onChange={() => setMode("all")}
                />
                {translate("Все доступные проекты")}
              </label>
              {mode === "selected" && (
                <div>
                  {projects.length > 8 && (
                    <label>
                      {translate("Поиск проектов")}
                      <input
                        type="search"
                        value={projectSearch}
                        onChange={(event) =>
                          setProjectSearch(event.target.value)
                        }
                      />
                    </label>
                  )}
                  <div
                    aria-busy={loading}
                    className="max-h-52 overflow-auto overscroll-contain"
                  >
                    {loading && (
                      <p role="status">{translate("Загружаем проекты…")}</p>
                    )}
                    <ErrorNotice>{projectError}</ErrorNotice>
                    {projectError && (
                      <button
                        type="button"
                        className={buttonStyles.secondary}
                        onClick={() => setLoadAttempt((value) => value + 1)}
                      >
                        {translate("Повторить")}
                      </button>
                    )}
                    {projects
                      .filter(({ name }) =>
                        name
                          .toLocaleLowerCase()
                          .includes(projectSearch.trim().toLocaleLowerCase()),
                      )
                      .map((p) => (
                        <label className="checkbox break-words" key={p.id}>
                          <input
                            type="checkbox"
                            checked={projectIds.includes(p.id)}
                            onChange={(event) => {
                              const checked = event.target.checked;
                              setProjectIds((current) =>
                                checked
                                  ? [...current, p.id]
                                  : current.filter((id) => id !== p.id),
                              );
                            }}
                          />
                          {p.name}
                        </label>
                      ))}
                  </div>
                </div>
              )}
            </fieldset>
            <fieldset className="mt-4 min-w-0">
              <legend>{translate("Разрешения")}</legend>
              {permissions
                .filter(
                  (item) =>
                    ["capture:read", "integration:read"].includes(item.id) &&
                    me.scopes.includes(item.id),
                )
                .map((item) => (
                  <label className="checkbox" key={item.id}>
                    <input
                      type="checkbox"
                      checked={selectedScopes.includes(item.id)}
                      onChange={(event) => {
                        const checked = event.target.checked;
                        setSelectedScopes((current) =>
                          checked
                            ? [...current, item.id]
                            : current.filter((id) => id !== item.id),
                        );
                      }}
                    />
                    {translate(item.label)}
                  </label>
                ))}
            </fieldset>
            <ErrorNotice>{error}</ErrorNotice>
            <MutationNotice action={action} />
            <button type="submit" className={buttonStyles.primary}>
              {translate("Выпустить токен")}
            </button>
          </MutationForm>
        </details>
      )}
      {secret && (
        <div className={sharedStyles.setup} aria-live="polite">
          <h2>{translate("Сохраните токен")}</h2>
          <p>{translate("Токен показывается один раз.")}</p>
          <input
            value={secret}
            readOnly
            aria-label={translate("Новый токен агента")}
            className="w-full font-mono"
          />
          <div className="flex flex-wrap gap-2">
            <button
              type="button"
              className={buttonStyles.secondary}
              onClick={() =>
                void navigator.clipboard
                  .writeText(secret)
                  .then(() => setCopied(true))
                  .catch(() => setCopied(false))
              }
            >
              {translate(copied ? "Скопировано" : "Копировать токен")}
            </button>
            <button
              type="button"
              className={buttonStyles.text}
              onClick={() => setSecret("")}
            >
              {translate("Закрыть")}
            </button>
          </div>
        </div>
      )}
    </section>
  );
}
