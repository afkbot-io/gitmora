import { useState } from "react";
import { readableError, type AuthConfig } from "../domain/context.js";
import { loginLocalePath, t as translate } from "../domain/locale.js";
import { LanguageSelect, useLocale } from "./LanguageSelect.js";
import { ErrorNotice } from "./shared.js";
import { buttonStyles } from "./ui.js";
import { AuthStory } from "./AuthStory.js";
import { Icon } from "./Icon.js";

/** Public presentation only. Passwords are handled by the shared hosted account flow. */
export function Login({
  config,
  checking,
  error,
  retryLogout,
  loginHref,
  onPassword,
}: {
  config: AuthConfig;
  checking: boolean;
  error: string;
  retryLogout: (() => Promise<void>) | undefined;
  loginHref?: string;
  onPassword?: (username: string, password: string) => Promise<void>;
}) {
  const locale = useLocale();
  const [passwordError, setPasswordError] = useState("");
  const [pending, setPending] = useState(false);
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
              error
            )}
          </ErrorNotice>
          <ErrorNotice>{passwordError}</ErrorNotice>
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
          ) : config.enabled ? (
            <>
              {config.password_enabled && onPassword && !loginHref && (
                <form
                  className="space-y-4 mb-4"
                  onSubmit={(event) => {
                    event.preventDefault();
                    const form = event.currentTarget;
                    const values = new FormData(form);
                    setPasswordError("");
                    setPending(true);
                    void onPassword(
                      String(values.get("username") ?? ""),
                      String(values.get("password") ?? ""),
                    )
                      .then(() => form.reset())
                      .catch((cause) => setPasswordError(readableError(cause)))
                      .finally(() => setPending(false));
                  }}
                >
                  <label className="block text-left">
                    {translate("Логин")}
                    <input
                      className="w-full mt-1"
                      name="username"
                      required
                      maxLength={80}
                      autoComplete="username"
                      autoCapitalize="none"
                      spellCheck={false}
                    />
                  </label>
                  <label className="block text-left">
                    {translate("Пароль")}
                    <input
                      className="w-full mt-1"
                      name="password"
                      type="password"
                      required
                      maxLength={72}
                      autoComplete="current-password"
                    />
                  </label>
                  <button
                    className={buttonStyles.primary + " w-full"}
                    type="submit"
                    disabled={pending}
                  >
                    {translate(pending ? "Входим…" : "Войти")}
                  </button>
                </form>
              )}
              {config.oidc_enabled !== false && (
                <a
                  className={
                    (config.password_enabled && !loginHref
                      ? buttonStyles.secondary
                      : buttonStyles.primary) + " action-link w-full"
                  }
                  href={loginLocalePath(loginHref ?? "/v1/auth/login", locale)}
                >
                  {translate(
                    config.password_enabled && !loginHref
                      ? "Войти через Keycloak"
                      : "Войти",
                  )}
                </a>
              )}
              {config.registration_enabled ? (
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
