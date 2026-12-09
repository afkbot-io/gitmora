import { useState, type FormEvent } from "react";
import { readableError } from "../domain/context.js";
import { ApiError } from "../transport/api.js";
import type { AuthConfig } from "../domain/context.js";
import { loginLocalePath, t as translate } from "../domain/locale.js";
import { LanguageSelect, useLocale } from "./LanguageSelect.js";
import { ErrorNotice } from "./shared.js";
import { buttonStyles } from "./ui.js";
import { AuthStory } from "./AuthStory.js";
import { Icon } from "./Icon.js";

export function Login({
  config,
  checking,
  error,
  retryLogout,
  passwordLogin,
  loginHref,
}: {
  config: AuthConfig;
  checking: boolean;
  error: string;
  retryLogout: (() => Promise<void>) | undefined;
  passwordLogin: (username: string, password: string) => Promise<void>;
  loginHref?: string;
}) {
  const locale = useLocale();
  const localSignIn = config.password_enabled && !loginHref;
  const [pending, setPending] = useState(false);
  const [passwordError, setPasswordError] = useState("");

  async function submitPassword(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const form = event.currentTarget;
    const data = new FormData(form);
    const username = data.get("username");
    const password = data.get("password");
    if (typeof username !== "string" || typeof password !== "string") return;
    setPending(true);
    setPasswordError("");
    try {
      await passwordLogin(username, password);
    } catch (e) {
      setPasswordError(
        e instanceof ApiError && e.status === 401
          ? "Неверный логин или пароль."
          : readableError(e),
      );
    } finally {
      const field = form.elements.namedItem("password");
      if (field instanceof HTMLInputElement) field.value = "";
      setPending(false);
    }
  }
  return (
    <div className="landing auth-shell">
      <a
        href="#landing-main"
        className="sr-only focus:not-sr-only focus:absolute focus:z-20 focus:bg-paper focus:p-3"
      >
        {translate("К содержимому")}
      </a>
      <AuthStory />
      <main id="landing-main" tabIndex={-1} className="landing-main auth-main">
        <div className="auth-language">
          <LanguageSelect compact />
        </div>
        <section className="auth-card" aria-labelledby="login-title">
          <div className="auth-icon">
            <Icon name="context" />
          </div>
          <h1 id="login-title">{translate("История разработки под рукой.")}</h1>
          <p className="auth-description">
            {translate(
              "Gitmora связывает сессии агентов с коммитами и MR/PR. Находите решения команды и продолжайте работу с нужным контекстом.",
            )}
          </p>
          <ErrorNotice>
            {retryLogout ? (
              <>
                {translate("Не удалось завершить сессию.")} {translate(error)}
              </>
            ) : (
              passwordError || error
            )}
          </ErrorNotice>
          {retryLogout ? (
            <button
              className={buttonStyles.secondary}
              onClick={() => void retryLogout()}
            >
              {translate("Повторить выход")}
            </button>
          ) : checking ? (
            <p role="status" className="text-sm text-muted">
              {translate("Подключаемся…")}
            </p>
          ) : config.enabled || localSignIn ? (
            <>
              {localSignIn && (
                <form
                  method="post"
                  className="mb-3 grid gap-3"
                  onSubmit={(event) => void submitPassword(event)}
                >
                  <label className="grid gap-1.5 text-sm font-semibold">
                    {translate("Логин")}
                    <input
                      name="username"
                      autoComplete="username"
                      autoCapitalize="none"
                      spellCheck={false}
                      maxLength={81}
                      required
                    />
                  </label>
                  <label className="grid gap-1.5 text-sm font-semibold">
                    {translate("Пароль")}
                    <input
                      name="password"
                      type="password"
                      autoComplete="current-password"
                      required
                    />
                  </label>
                  <button
                    className={buttonStyles.primary}
                    type="submit"
                    disabled={pending}
                  >
                    {translate(pending ? "Входим…" : "Войти")}
                  </button>
                </form>
              )}
              {config.enabled && (
                <a
                  className={`${localSignIn ? buttonStyles.secondary : buttonStyles.primary} action-link w-full`}
                  href={loginLocalePath(loginHref ?? "/v1/auth/login", locale)}
                >
                  {translate(localSignIn ? "Войти через Keycloak" : "Войти")}
                </a>
              )}
              {config.registration_enabled && !loginHref ? (
                <p className="text-sm mt-6 mb-0 text-center text-muted">
                  {translate("Впервые здесь?")}{" "}
                  <a href={loginLocalePath("/v1/auth/register", locale)}>
                    {translate("Создать аккаунт")}
                  </a>
                </p>
              ) : (
                <p className="text-sm mt-6 mb-0 text-center text-muted">
                  {translate(
                    "За доступом обратитесь к администратору команды.",
                  )}
                </p>
              )}
            </>
          ) : (
            <p role="status" className="text-sm text-muted">
              {translate(
                "Вход пока недоступен. Обратитесь к администратору команды.",
              )}
            </p>
          )}
        </section>
      </main>
    </div>
  );
}
