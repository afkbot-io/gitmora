import { useEffect, useId, useRef, useState } from "react";
import { useMemo } from "react";
import { t as translate } from "../domain/locale.js";
import { readableError as errorText } from "../domain/context.js";
import type { ApiClient } from "../transport/api.js";
import { buttonStyles, sharedStyles } from "./ui.js";
import { ErrorNotice } from "./shared.js";
const roles = [
  ["reader", "Чтение"],
  ["writer", "Чтение и запись"],
] as const;
type Role = (typeof roles)[number][0];
const defaultRole = roles[0][0];
type Method = "POST" | "PATCH" | "PUT" | "DELETE";
type Group = {
  id: string;
  name: string;
  role: Role | null;
  editable: boolean;
  memberCount: number;
  projectCount: number;
};
type Participant = { id: string; name: string; account: string; role: Role };
function groupApi(client: ApiClient) {
  return {
    list: (path: string, signal: AbortSignal) =>
      client.request<Group[]>(path, undefined, signal),
    members: (path: string, signal: AbortSignal) =>
      client.request<Participant[]>(path, undefined, signal),
    create: (path: string, body: object) =>
      client.mutate<{ id: string }>("POST", path, body),
    change: (method: Exclude<Method, "POST">, path: string, body?: object) =>
      client.mutate(method, path, body),
  };
}

export function ParticipantGroups({
  projectId,
  client,
  onAccessChange,
}: {
  projectId: string;
  client: ApiClient;
  onAccessChange: () => void;
}) {
  type Confirmation = {
    text: string;
    label: string;
    path: string;
    success: string;
  };
  const id = useId();
  const base = `/v1/projects/${projectId}/groups`;
  const api = useMemo(() => groupApi(client), [client]);
  const [groups, setGroups] = useState<Group[]>();
  const [roster, setRoster] = useState<{
    groupId: string;
    members: Participant[];
  }>();
  const [selected, setSelected] = useState("");
  const [revision, setRevision] = useState(0);
  const [loadError, setLoadError] = useState("");
  const [rosterError, setRosterError] = useState("");
  const [error, setError] = useState("");
  const [status, setStatus] = useState("");
  const [confirm, setConfirm] = useState<Confirmation>();
  const [busy, setBusy] = useState(false);
  const confirmField = useRef<HTMLDivElement>(null);
  useEffect(() => confirmField.current?.focus(), [confirm]);
  const group = groups?.find((item) => item.id === selected);
  const groupId = group?.id;
  const editable = group?.editable ?? false;
  const members = roster?.groupId === groupId ? roster?.members : undefined;
  const groupPath = `${base}/${groupId}`;

  useEffect(() => {
    const controller = new AbortController();
    setLoadError("");
    void api
      .list(base, controller.signal)
      .then((rows) => {
        if (controller.signal.aborted) return;
        setGroups(rows);
        setSelected((previous) =>
          rows.some((row) => row.id === previous)
            ? previous
            : (rows.find((item) => item.role)?.id ?? rows[0]?.id ?? ""),
        );
      })
      .catch((failure) => {
        if (!controller.signal.aborted) setLoadError(errorText(failure));
      });
    return () => controller.abort();
  }, [api, base, revision]);

  useEffect(() => {
    if (!groupId || !editable) return;
    const controller = new AbortController();
    setRosterError("");
    void api
      .members(`${groupPath}/members`, controller.signal)
      .then((rows) => {
        if (!controller.signal.aborted) setRoster({ groupId, members: rows });
      })
      .catch((failure) => {
        if (!controller.signal.aborted) setRosterError(errorText(failure));
      });
    return () => controller.abort();
  }, [api, editable, groupId, groupPath, revision]);

  async function change(
    method: Method,
    path: string,
    success: string,
    body?: object,
    form?: HTMLFormElement,
  ) {
    setBusy(true);
    setError("");
    setStatus("");
    try {
      if (method === "POST") {
        const created = await api.create(path, body ?? {});
        setSelected(created.id);
      } else {
        await api.change(method, path, body);
      }
      form?.reset();
      setConfirm(undefined);
      setRevision((value) => value + 1);
      setStatus(success);
      if (method !== "POST" && method !== "PATCH") onAccessChange();
    } catch (failure) {
      setError(errorText(failure));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className={sharedStyles.setup} aria-labelledby={id + "-title"}>
      <h2 id={id + "-title"}>{translate("Группы участников")}</h2>
      <p className="text-muted">
        {translate(
          "Подключайте одну группу к нескольким проектам. Изменения состава действуют во всех подключённых проектах.",
        )}
      </p>
      {loadError && <ErrorNotice>{loadError}</ErrorNotice>}
      {loadError && (
        <button
          className={buttonStyles.secondary}
          type="button"
          onClick={() => setRevision((value) => value + 1)}
        >
          {translate("Повторить загрузку")}
        </button>
      )}
      {!groups && !loadError && (
        <p role="status">{translate("Загрузка групп…")}</p>
      )}
      <fieldset className="grid gap-4 border-0 p-0 min-w-0" disabled={busy}>
        {groups &&
          (groups.length ? (
            <label>
              {translate("Группа")}
              <select
                value={selected}
                onChange={(event) => {
                  setRosterError("");
                  setError("");
                  setStatus("");
                  setConfirm(undefined);
                  setSelected(event.target.value);
                }}
              >
                <option value="" disabled>
                  {translate("Выберите группу")}
                </option>
                {groups.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.role
                      ? translate("{0} · подключена", item.name)
                      : item.name}
                  </option>
                ))}
              </select>
            </label>
          ) : (
            <p className="text-muted">
              {translate(
                "Нет групп. Создайте первую, чтобы выдать доступ нескольким участникам.",
              )}
            </p>
          ))}
        {groups && (
          <details open={groups.length === 0 || undefined}>
            <summary>{translate("Новая группа")}</summary>
            <form
              className="grid gap-2 min-w-0"
              onSubmit={(event) => {
                event.preventDefault();
                const form = event.currentTarget;
                const name = new FormData(form).get("name");
                void change(
                  "POST",
                  base,
                  translate("Группа создана"),
                  { name },
                  form,
                );
              }}
            >
              <label>
                {translate("Название группы")}
                <input name="name" required maxLength={120} />
              </label>
              <button className={buttonStyles.primary} type="submit">
                {translate("Создать группу")}
              </button>
            </form>
          </details>
        )}
        {group && (
          <div className="grid gap-4 min-w-0" key={group.id}>
            <p className="text-muted">
              {translate(
                "Участников {0} · проектов {1}",
                group.memberCount,
                group.projectCount,
              )}
            </p>
            <form
              key={group.id + group.role}
              className="grid gap-2 min-w-0"
              onSubmit={(event) => {
                event.preventDefault();
                const role = new FormData(event.currentTarget).get("role");
                void change(
                  "PUT",
                  groupPath,
                  group.role
                    ? translate("Доступ обновлён")
                    : translate("Группа подключена"),
                  { role },
                );
              }}
            >
              <RoleField
                label={translate("Максимальная роль в проекте")}
                role={group.role ?? defaultRole}
                aria-describedby={id + "-cap"}
              />
              <p className="text-muted" id={id + "-cap"}>
                {translate(
                  "Роль в проекте ограничена ролью участника в группе и выбранным максимумом.",
                )}
              </p>
              <div className="flex flex-wrap gap-2">
                <button className={buttonStyles.primary} type="submit">
                  {group.role
                    ? translate("Сохранить доступ")
                    : translate("Подключить к проекту")}
                </button>
                {group.role && (
                  <button
                    className={buttonStyles.secondary}
                    type="button"
                    onClick={() =>
                      setConfirm({
                        text: translate(
                          "Доступ через группу в этом проекте будет отозван.",
                        ),
                        label: translate("Отключить от проекта"),
                        path: groupPath,
                        success: translate("Группа отключена"),
                      })
                    }
                  >
                    {translate("Отключить от проекта")}
                  </button>
                )}
              </div>
            </form>
            {editable ? (
              <div className="grid gap-4 min-w-0">
                <h3>{translate("Состав группы")}</h3>
                {rosterError && <ErrorNotice>{rosterError}</ErrorNotice>}
                {rosterError && (
                  <button
                    className={buttonStyles.secondary}
                    type="button"
                    onClick={() => setRevision((value) => value + 1)}
                  >
                    {translate("Повторить загрузку")}
                  </button>
                )}
                {!members && !rosterError && (
                  <p role="status">{translate("Загрузка участников…")}</p>
                )}
                {members?.length === 0 && (
                  <p className="text-muted">
                    {translate("В группе пока нет участников.")}
                  </p>
                )}
                {members?.map((member) => (
                  <div
                    key={member.id}
                    className="grid min-w-0 gap-2 border-t border-line pt-3"
                  >
                    <div className="wrap-anywhere">
                      <strong>{member.name}</strong>
                      <p className="text-muted">{member.account}</p>
                    </div>
                    <form
                      className="grid gap-2 min-w-0"
                      key={member.role}
                      onSubmit={(event) => {
                        event.preventDefault();
                        const role = new FormData(event.currentTarget).get(
                          "role",
                        );
                        if (role !== member.role)
                          void change(
                            "PUT",
                            groupPath + "/members",
                            translate("Роль обновлена"),
                            { account: member.account, role },
                          );
                      }}
                    >
                      <RoleField
                        label={translate("Роль участника {0}", member.name)}
                        role={member.role}
                      />
                      <div className="flex flex-wrap gap-2">
                        <button
                          className={buttonStyles.secondary}
                          type="submit"
                        >
                          {translate("Сохранить роль")}
                        </button>
                        <button
                          className={buttonStyles.secondary}
                          type="button"
                          onClick={() =>
                            setConfirm({
                              text: translate(
                                "Убрать {0} из группы во всех подключённых проектах?",
                                member.name,
                              ),
                              label: translate("Убрать из группы"),
                              path: groupPath + "/members/" + member.id,
                              success: translate("Участник удалён из группы"),
                            })
                          }
                        >
                          {translate("Убрать из группы")}
                        </button>
                      </div>
                    </form>
                  </div>
                ))}
                <form
                  className="grid gap-2 min-w-0"
                  onSubmit={(event) => {
                    event.preventDefault();
                    const form = event.currentTarget;
                    const values = new FormData(form);
                    void change(
                      "PUT",
                      groupPath + "/members",
                      translate("Участник добавлен в группу"),
                      {
                        account: values.get("account"),
                        role: values.get("role"),
                      },
                      form,
                    );
                  }}
                >
                  <p className="text-muted">
                    {translate(
                      "Добавляйте тех, у кого уже есть аккаунт в сервисе.",
                    )}
                  </p>
                  <label>
                    {translate("Email или логин участника")}
                    <input
                      name="account"
                      type="text"
                      required
                      maxLength={254}
                    />
                  </label>
                  <RoleField
                    label={translate("Роль в группе")}
                    role={defaultRole}
                  />
                  <button className={buttonStyles.primary} type="submit">
                    {translate("Добавить в группу")}
                  </button>
                </form>
                <details>
                  <summary>{translate("Управление группой")}</summary>
                  <form
                    key={group.name}
                    className="grid gap-2 min-w-0"
                    onSubmit={(event) => {
                      event.preventDefault();
                      const name = new FormData(event.currentTarget).get(
                        "name",
                      );
                      void change(
                        "PATCH",
                        groupPath,
                        translate("Группа переименована"),
                        { name },
                      );
                    }}
                  >
                    <label>
                      {translate("Название группы")}
                      <input
                        name="name"
                        defaultValue={group.name}
                        required
                        maxLength={120}
                      />
                    </label>
                    <div className="flex flex-wrap gap-2">
                      <button className={buttonStyles.secondary} type="submit">
                        {translate("Переименовать")}
                      </button>
                      <button
                        className={buttonStyles.dangerOutline}
                        type="button"
                        onClick={() =>
                          setConfirm({
                            text: translate(
                              "Удаление группы отзовёт доступ через неё во всех подключённых проектах.",
                            ),
                            label: translate("Удалить группу"),
                            path: groupPath + "/definition",
                            success: translate("Группа удалена"),
                          })
                        }
                      >
                        {translate("Удалить группу")}
                      </button>
                    </div>
                  </form>
                </details>
              </div>
            ) : (
              <p className="text-muted">
                {translate("Составом управляет владелец группы.")}
              </p>
            )}
          </div>
        )}
        {confirm && (
          <div
            className="grid gap-2 rounded-md border border-line p-3"
            ref={confirmField}
            tabIndex={-1}
            aria-labelledby={id + "-confirm"}
            role="group"
          >
            <p id={id + "-confirm"}>{confirm.text}</p>
            <div className="flex flex-wrap gap-2">
              <button
                className={buttonStyles.dangerOutline}
                type="button"
                onClick={() =>
                  void change("DELETE", confirm.path, confirm.success)
                }
              >
                {confirm.label}
              </button>
              <button
                className={buttonStyles.secondary}
                type="button"
                onClick={() => setConfirm(undefined)}
              >
                {translate("Отмена")}
              </button>
            </div>
          </div>
        )}
        {error && <ErrorNotice>{error}</ErrorNotice>}
        {status && (
          <p className="text-muted" role="status">
            {status}
          </p>
        )}
      </fieldset>
    </section>
  );
}

function RoleField({
  label,
  role,
  ...props
}: {
  label: string;
  role: Role;
  "aria-describedby"?: string;
}) {
  return (
    <label>
      {label}
      <select name="role" defaultValue={role} {...props}>
        {roles.map(([value, name]) => (
          <option value={value} key={value}>
            {translate(name)}
          </option>
        ))}
      </select>
    </label>
  );
}
