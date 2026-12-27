"use client";

import MadeBy from "@/shared/components/MadeBy";
import { APP_CONFIG } from "@/shared/constants/config";
import { useId, useState, useEffect } from "react";
import PropTypes from "prop-types";
import Button from "@/shared/components/Button";
import ThemeToggle from "@/shared/components/ThemeToggle";
import WaterMark from "@/shared/components/WaterMark";
import useWelcomeStore from "@/store/welcomeStore";

function PasswordField({ label, error, value, onChange, ...props }) {
  const id = useId();
  const [visible, setVisible] = useState(false);
  return (
    <div className="kz-login-field">
      <label htmlFor={id}>{label}</label>
      <div className={`kz-login-input ${error ? "is-bad" : ""}`}>
        <input
          {...props}
          id={id}
          type={visible ? "text" : "password"}
          value={value}
          onChange={onChange}
          required
          spellCheck={false}
          autoCapitalize="off"
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? `${id}-error` : undefined}
        />
        <button
          type="button"
          onClick={() => setVisible((v) => !v)}
          aria-pressed={visible}
          aria-label="Show password"
          title={visible ? "Hide password" : "Show password"}
        >
          <span className="material-symbols-outlined" aria-hidden="true">{visible ? "visibility_off" : "visibility"}</span>
        </button>
      </div>
      {error && <p id={`${id}-error`} role="alert" className="kz-login-bad">{error}</p>}
    </div>
  );
}

PasswordField.propTypes = {
  label: PropTypes.string.isRequired,
  error: PropTypes.string,
  value: PropTypes.string.isRequired,
  onChange: PropTypes.func.isRequired,
};

export default function LoginPage() {
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [resetHint, setResetHint] = useState("");
  const [retryAfter, setRetryAfter] = useState(0);
  const [loading, setLoading] = useState(false);
  const [ssoError, setSsoError] = useState("");
  const [hasPassword, setHasPassword] = useState(null);
  const [usingDefault, setUsingDefault] = useState(false);
  const [authMode, setAuthMode] = useState("password");
  const [ssoType, setSsoType] = useState("oidc");
  const [oidcConfigured, setOidcConfigured] = useState(false);
  const [oidcLoginLabel, setOidcLoginLabel] = useState("Sign in with OIDC");
  const [samlConfigured, setSamlConfigured] = useState(false);
  const [samlLoginLabel, setSamlLoginLabel] = useState("Sign in with SAML SSO");
  const [mustChange, setMustChange] = useState(false);
  const [newPassword, setNewPassword] = useState("");
  const [keyLogin, setKeyLogin] = useState(false); // the owner lets key holders in
  const [withKey, setWithKey] = useState(false);
  const [apiKey, setApiKey] = useState("");
  const showWelcome = useWelcomeStore((s) => s.show); // it opens the dashboard

  // Countdown for rate-limit
  useEffect(() => {
    if (retryAfter <= 0) return;
    const id = setInterval(() => setRetryAfter((s) => (s > 0 ? s - 1 : 0)), 1000);
    return () => clearInterval(id);
  }, [retryAfter]);

  // A failed SSO sign-in comes back here with its reason.
  useEffect(() => {
    const reason = new URLSearchParams(window.location.search).get("error");
    if (reason) setSsoError(reason);
  }, []);

  useEffect(() => {
    async function checkAuth() {
      const controller = new AbortController();
      const timeoutId = setTimeout(() => controller.abort(), 5000);
      const baseUrl = typeof window !== "undefined" ? window.location.origin : "";

      try {
        const res = await fetch(`${baseUrl}/api/auth/status`, {
          signal: controller.signal,
        });
        clearTimeout(timeoutId);

        if (res.ok) {
          const data = await res.json();
          const forKey = data.apiKeyLogin === true && new URLSearchParams(window.location.search).get("with") === "key";
          setKeyLogin(data.apiKeyLogin === true);
          setWithKey(forKey);
          if (!forKey && (data.authenticated === true || data.requireLogin === false)) {
            window.location.assign("/dashboard");
            return;
          }
          setHasPassword(!!data.hasPassword);
          setUsingDefault(data.usingDefaultPassword === true);
          setAuthMode(data.authMode || "password");
          setSsoType(data.ssoType || "oidc");
          setOidcConfigured(data.oidcConfigured === true);
          setOidcLoginLabel(data.oidcLoginLabel || "Sign in with OIDC");
          setSamlConfigured(data.samlConfigured === true);
          setSamlLoginLabel(data.samlLoginLabel || "Sign in with SAML SSO");
        } else {
          // Safe fallback on non-OK response to avoid infinite loading state.
          setHasPassword(true);
        }
      } catch (err) {
        clearTimeout(timeoutId);
        setHasPassword(true);
      }
    }
    checkAuth();
  }, []);

  const handleLogin = async (e) => {
    e.preventDefault();
    setLoading(true);
    setError("");
    setResetHint("");

    try {
      const res = await fetch("/api/auth/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password }),
      });

      if (res.ok) {
        const data = await res.json();
        if (data.mustChangePassword) {
          setMustChange(true);
          return;
        }
        showWelcome();
      } else {
        const data = await res.json();
        setError(data.error || "Invalid password");
        if (data.resetHint) setResetHint(data.resetHint);
        if (data.retryAfter) setRetryAfter(Number(data.retryAfter));
      }
    } catch (err) {
      setError("An error occurred. Please try again.");
    } finally {
      setLoading(false);
    }
  };

  const handleKeyLogin = async (e) => {
    e.preventDefault();
    setLoading(true);
    setError("");
    try {
      const res = await fetch("/api/auth/key", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ apiKey: apiKey.trim() }),
      });
      if (res.ok) {
        window.location.assign("/portal/");
        return;
      }
      const data = await res.json();
      setError(data.error || "Invalid API key");
      if (data.retryAfter) setRetryAfter(Number(data.retryAfter));
    } catch (err) {
      setError("An error occurred. Please try again.");
    }
    setLoading(false);
  };

  const switchLogin = (toKey) => {
    setWithKey(toKey);
    setError("");
    setSsoError("");
    setResetHint("");
    setRetryAfter(0); // each way counts its own attempts
  };

  // Force a new password before entering the dashboard (default + remote).
  const handleSetNewPassword = async (e) => {
    e.preventDefault();
    setLoading(true);
    setError("");
    try {
      const res = await fetch("/api/settings", {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ currentPassword: password, newPassword }),
      });
      if (res.ok) {
        showWelcome();
      } else {
        const data = await res.json();
        setError(data.error || "Failed to set password");
      }
    } catch (err) {
      setError("An error occurred. Please try again.");
    } finally {
      setLoading(false);
    }
  };

  const handleOidcLogin = () => {
    window.location.href = "/api/auth/oidc/start";
  };

  const handleSamlLogin = () => {
    window.location.href = "/api/auth/saml/start";
  };

  const isSsoEnabled = ["sso", "oidc", "saml", "both"].includes(authMode);
  const activeSsoType = ssoType || (authMode === "saml" ? "saml" : "oidc");

  const samlAvailable = isSsoEnabled && activeSsoType === "saml" && samlConfigured;
  const oidcAvailable = isSsoEnabled && activeSsoType === "oidc" && oidcConfigured;
  const ssoAvailable = samlAvailable || oidcAvailable;

  const passwordAvailable = authMode === "password" || authMode === "both" || !ssoAvailable;

  // Show loading state while checking password
  if (hasPassword === null) {
    return (
      <div className="min-h-dvh flex items-center justify-center bg-bg lg-app-shell p-4">
        <div className="text-center">
          <div className="inline-block animate-spin rounded-full h-8 w-8 border-b-2 border-primary"></div>
          <p className="text-text-muted mt-4">Loading...</p>
        </div>
      </div>
    );
  }

  const ssoName = activeSsoType === "saml" ? "SAML SSO" : "OIDC";
  let subtitle = "Enter your password to access the dashboard";
  if (samlAvailable) subtitle = "Sign in with SAML 2.0 Single Sign-On";
  if (oidcAvailable) subtitle = "Sign in with your OIDC provider to access the dashboard";
  if (ssoAvailable && passwordAvailable) subtitle = "Use single sign-on or your password";
  if (withKey) subtitle = "See the usage, limits and models of your key";
  if (mustChange) subtitle = "Set a new password before accessing the dashboard remotely.";

  return (
    <div className="kz-login-page bg-bg lg-stage lg-app-shell">
      <main className="kz-login lg-surface">
        <div className="kz-login-brand">
          <p>{APP_CONFIG.name}</p>
          <span className="kz-login-tagline">{APP_CONFIG.description}</span>
          <WaterMark className="kz-login-mark" />
        </div>

        <div className="kz-login-body">
          <WaterMark className="kz-login-logo" />
          <h1>{mustChange ? "New password" : withKey ? "Sign in with an API key" : "Sign in"}</h1>
          <p className="kz-login-sub">{subtitle}</p>

          {mustChange ? (
            <form onSubmit={handleSetNewPassword} className="kz-login-form">
              <PasswordField
                label="New password"
                autoComplete="new-password"
                placeholder="Enter new password"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
                autoFocus
                error={error}
              />
              <Button type="submit" size="lg" fullWidth loading={loading} disabled={!newPassword}>
                Set password
              </Button>
            </form>
          ) : withKey ? (
            <form onSubmit={handleKeyLogin} className="kz-login-form">
              <PasswordField
                key="api-key"
                label="API key"
                autoComplete="off"
                placeholder="sk-..."
                value={apiKey}
                onChange={(e) => setApiKey(e.target.value)}
                autoFocus
                error={error}
              />
              <Button type="submit" size="lg" fullWidth loading={loading} disabled={retryAfter > 0 || !apiKey.trim()}>
                {retryAfter > 0 ? `Wait ${retryAfter}s` : "Login"}
              </Button>
              <button type="button" className="kz-login-switch" onClick={() => switchLogin(false)}>Sign in as the owner</button>
            </form>
          ) : (
            <div className="kz-login-form">
              {ssoError && (
                <p role="alert" className="kz-login-bad">
                  Sign-in failed: {ssoError}
                </p>
              )}
              {ssoAvailable && (
                <Button
                  variant={passwordAvailable ? "secondary" : "primary"}
                  size="lg"
                  fullWidth
                  onClick={samlAvailable ? handleSamlLogin : handleOidcLogin}
                >
                  {samlAvailable ? samlLoginLabel : oidcLoginLabel}
                </Button>
              )}
              {ssoAvailable && passwordAvailable && <p className="kz-login-or"><span>or</span></p>}

              {passwordAvailable ? (
                <form onSubmit={handleLogin} className="kz-login-form">
                  {isSsoEnabled && !ssoAvailable && (
                    <p className="kz-login-warn">
                      {ssoName} login is enabled, but configuration is incomplete. Password login is still available for recovery.
                    </p>
                  )}
                  <div>
                    <PasswordField
                      label="Password"
                      autoComplete="current-password"
                      placeholder="Enter password"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      autoFocus={!oidcAvailable}
                      error={error}
                    />
                    {resetHint && !error.includes("reset-password") && (
                      <p className="kz-login-hint">
                        Forgot password? Run <code>./9flow-go reset-password</code> on the machine running the router.
                      </p>
                    )}
                  </div>
                  <Button type="submit" size="lg" fullWidth loading={loading} disabled={retryAfter > 0}>
                    {retryAfter > 0 ? `Wait ${retryAfter}s` : "Login"}
                  </Button>
                </form>
              ) : (
                error && <p role="alert" className="kz-login-bad">{error}</p>
              )}
              {keyLogin && (
                <button type="button" className="kz-login-switch" onClick={() => switchLogin(true)}>Sign in with an API key</button>
              )}
            </div>
          )}

          {usingDefault && passwordAvailable && !mustChange && !withKey && (
            <p className="kz-login-foot">
              <span>Default password is</span> <code>123456</code>
              <span>Change it in Settings to sign in from other devices.</span>
            </p>
          )}
          <ThemeToggle className="kz-login-theme" />
        </div>
      </main>
      <MadeBy />
    </div>
  );
}
