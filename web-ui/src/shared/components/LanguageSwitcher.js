"use client";

import { useState, useEffect, useRef } from "react";
import { createPortal } from "react-dom";
import PropTypes from "prop-types";
import { LOCALES } from "@/i18n/config";
import { getPreferredLocale, savePreferredLocale } from "@/i18n/preference";
import { reloadTranslations } from "@/i18n/runtime";
import Flag from "./Flag";
import { useDialogBehavior } from "./Modal";

// Locale display names and flags - will be translated by runtime i18n
const getLocaleInfo = (locale) => {
  const locales = {
    "en": { name: "English", flag: "🇺🇸" },
    "vi": { name: "Tiếng Việt", flag: "🇻🇳" },
    "zh-CN": { name: "简体中文", flag: "🇨🇳" },
    "zh-TW": { name: "繁體中文", flag: "🇹🇼" },
    "ja": { name: "日本語", flag: "🇯🇵" },
    "pt-BR": { name: "Português (Brasil)", flag: "🇧🇷" },
    "pt-PT": { name: "Português (Portugal)", flag: "🇵🇹" },
    "ko": { name: "한국어", flag: "🇰🇷" },
    "es": { name: "Español", flag: "🇪🇸" },
    "de": { name: "Deutsch", flag: "🇩🇪" },
    "fr": { name: "Français", flag: "🇫🇷" },
    "he": { name: "עברית", flag: "🇮🇱" },
    "ar": { name: "العربية", flag: "🇸🇦" },
    "ru": { name: "Русский", flag: "🇷🇺" },
    "pl": { name: "Polski", flag: "🇵🇱" },
    "cs": { name: "Čeština", flag: "🇨🇿" },
    "nl": { name: "Nederlands", flag: "🇳🇱" },
    "tr": { name: "Türkçe", flag: "🇹🇷" },
    "uk": { name: "Українська", flag: "🇺🇦" },
    "tl": { name: "Tagalog", flag: "🇵🇭" },
    "id": { name: "Indonesia", flag: "🇮🇩" },
    "th": { name: "ไทย", flag: "🇹🇭" },
    "km": { name: "ខ្មែរ", flag: "🇰🇭" },
    "hi": { name: "हिन्दी", flag: "🇮🇳" },
    "bn": { name: "বাংলা", flag: "🇧🇩" },
    "ur": { name: "اردو", flag: "🇵🇰" },
    "ro": { name: "Română", flag: "🇷🇴" },
    "sv": { name: "Svenska", flag: "🇸🇪" },
    "it": { name: "Italiano", flag: "🇮🇹" },
    "el": { name: "Ελληνικά", flag: "🇬🇷" },
    "hu": { name: "Magyar", flag: "🇭🇺" },
    "fi": { name: "Suomi", flag: "🇫🇮" },
    "da": { name: "Dansk", flag: "🇩🇰" },
    "no": { name: "Norsk", flag: "🇳🇴" },
    "fa": { name: "فارسی", flag: "🇮🇷" }
  };
  return locales[locale] || { name: locale, flag: "🌐" };
};

// English names, to find a language whose own script you cannot type.
const englishNames = new Intl.DisplayNames(["en"], { type: "language" });
const englishName = (locale) => englishNames.of({ "zh-CN": "zh-Hans", "zh-TW": "zh-Hant" }[locale] || locale);

const LANGUAGES = LOCALES
  .map((code) => ({ code, ...getLocaleInfo(code), english: englishName(code) }))
  .sort((a, b) => a.english.localeCompare(b.english, "en"));

const plain = (text) => text.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

// Mounted while the dialog is open, so the search starts empty each time.
function LanguagePicker({ locale, pending, onPick }) {
  const [query, setQuery] = useState("");
  const searchRef = useRef(null);
  const activeRef = useRef(null);
  const wanted = plain(query.trim());
  const found = LANGUAGES.filter((l) => [l.name, l.english, l.code].some((t) => plain(t).includes(wanted)));

  useEffect(() => {
    activeRef.current?.scrollIntoView({ block: "center" });
    // After the dialog focused its first control; not on touch, where it would open the keyboard.
    const timer = setTimeout(() => {
      if (window.matchMedia("(pointer: fine)").matches) searchRef.current?.focus({ preventScroll: true });
    }, 0);
    return () => clearTimeout(timer);
  }, []);

  return (
    <>
      <form
        className="kz-lang-search"
        onSubmit={(e) => {
          e.preventDefault();
          if (wanted && found.length > 0) onPick(found[0].code);
        }}
      >
        <span className="material-symbols-outlined" aria-hidden="true">search</span>
        <input
          ref={searchRef}
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Search language..."
          aria-label="Search language..."
          autoComplete="off"
          spellCheck={false}
        />
      </form>
      <div className="kz-lang-body custom-scrollbar">
        {found.length === 0 && <p className="kz-lang-none">No languages found.</p>}
        <div className="kz-lang-list" data-i18n-skip="true">
          {found.map((l) => {
            const active = l.code === locale;
            return (
              <button
                key={l.code}
                ref={active ? activeRef : undefined}
                type="button"
                aria-pressed={active}
                disabled={pending}
                onClick={() => onPick(l.code)}
                className={`kz-lang ${active ? "is-active" : ""}`}
              >
                <span className="kz-lang-flag" aria-hidden="true"><Flag emoji={l.flag} /></span>
                <span className="min-w-0">
                  <bdi className="kz-lang-name" lang={l.code}>{l.name}</bdi>
                  {l.english !== l.name && <span className="kz-lang-english">{l.english}</span>}
                </span>
                {active && <span className="material-symbols-outlined" aria-hidden="true">check</span>}
              </button>
            );
          })}
        </div>
      </div>
    </>
  );
}

LanguagePicker.propTypes = {
  locale: PropTypes.string.isRequired,
  pending: PropTypes.bool,
  onPick: PropTypes.func.isRequired,
};

export default function LanguageSwitcher({ className = "", isOpen: controlledOpen, onClose, hideTrigger = false }) {
  const [locale, setLocale] = useState("en");
  const [isPending, setIsPending] = useState(false);
  const [internalOpen, setInternalOpen] = useState(false);
  const modalRef = useRef(null);

  const isControlled = typeof controlledOpen === "boolean";
  const isOpen = isControlled ? controlledOpen : internalOpen;
  const setIsOpen = (value, nextLocale = locale) => {
    if (isControlled) {
      if (!value && onClose) onClose(nextLocale);
    } else {
      setInternalOpen(value);
    }
  };

  useDialogBehavior({ isOpen, onClose: () => setIsOpen(false), panelRef: modalRef });

  useEffect(() => {
    setLocale(getPreferredLocale());
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale;
  }, [locale]);

  // Close modal when clicking outside
  useEffect(() => {
    function handleClickOutside(event) {
      if (modalRef.current && !modalRef.current.contains(event.target)) {
        setIsOpen(false);
      }
    }
    if (isOpen) {
      document.addEventListener("mousedown", handleClickOutside);
      return () => document.removeEventListener("mousedown", handleClickOutside);
    }
  }, [isOpen]);

  const handleSetLocale = async (nextLocale) => {
    if (isPending) return;
    if (nextLocale === locale) {
      setIsOpen(false);
      return;
    }

    setIsPending(true);
    try {
      await savePreferredLocale(nextLocale);

      // Reload translations without full page reload
      await reloadTranslations();
      setLocale(nextLocale);
      setIsOpen(false, nextLocale);
    } catch (err) {
      console.error("Failed to set locale:", err);
    } finally {
      setIsPending(false);
    }
  };

  return (
    <div className={className}>
      {/* Trigger button */}
      {!hideTrigger && (
        <button
          type="button"
          onClick={() => setIsOpen(!isOpen)}
          disabled={isPending}
          className="flex items-center gap-2 px-3 py-2 rounded-full text-text-muted hover:text-text-main hover:bg-white/45 dark:hover:bg-white/8 transition-colors"
          title="Language"
          aria-label="Change language"
          aria-haspopup="dialog"
          aria-expanded={isOpen}
          data-i18n-skip="true"
        >
          <span className="material-symbols-outlined text-[20px]">language</span>
          <span className="text-sm font-medium">{getLocaleInfo(locale).name}</span>
          <span className="text-lg"><Flag emoji={getLocaleInfo(locale).flag} /></span>
        </button>
      )}

      {/* Portal modal - renders at document.body to avoid parent layout constraints */}
      {isOpen && createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
          {/* Overlay */}
          <div
            className="absolute inset-0 lg-scrim"
            onClick={() => setIsOpen(false)}
          />

          {/* Modal content */}
          <div
            ref={modalRef}
            role="dialog"
            aria-modal="true"
            aria-label="Select Language"
            tabIndex={-1}
            className="relative w-full kz-dialog kz-lang-dialog lg-materialize flex flex-col"
          >
            {/* Modal header */}
            <div className="kz-dialog-head">
              <h2 className="min-w-0 truncate text-[15px] font-medium tracking-[-0.01em] text-text-main">Select Language</h2>
              <button
                type="button"
                onClick={() => setIsOpen(false)}
                className="kz-dialog-close"
                aria-label="Close"
              >
                <span className="material-symbols-outlined text-[20px]">close</span>
              </button>
            </div>

            <LanguagePicker locale={locale} pending={isPending} onPick={handleSetLocale} />
          </div>
        </div>,
        document.body
      )}
    </div>
  );
}
