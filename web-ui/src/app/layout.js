import localFont from "next/font/local";
import "./globals.css";
import { ThemeProvider } from "@/shared/components/ThemeProvider";
import { RuntimeI18nProvider } from "@/i18n/RuntimeI18nProvider";
import WelcomeScreen from "@/shared/components/WelcomeScreen";
import FarewellScreen from "@/shared/components/FarewellScreen";

// 9FlowGo: exported as static files served by the Go binary. Server-side
// start-up (bootstrap, console capture, outbound proxy) lives in Go, and
// analytics is left out.

// Keyzerra type: Outfit Regular for text, Medium for headings. The Medium file
// also serves semibold/bold so the UI never shows a synthesized bold.
const outfit = localFont({
  src: [
    { path: "./fonts/outfit-400.woff2", weight: "100 450", style: "normal" },
    { path: "./fonts/outfit-500.woff2", weight: "451 900", style: "normal" },
  ],
  variable: "--font-outfit",
  display: "swap",
});

export const metadata = {
  title: "9FlowGo - High Performance AI Routing Infrastructure",
  description: "One endpoint for all your AI providers. Manage keys, monitor usage, and scale effortlessly.",
  icons: {
    icon: "/favicon.svg",
    apple: "/icons/apple-touch-icon.png",
  },
};

export const viewport = {
  width: "device-width",
  initialScale: 1,
  viewportFit: "cover",
  themeColor: [
    { media: "(prefers-color-scheme: light)", color: "#E8E6DC" },
    { media: "(prefers-color-scheme: dark)", color: "#1D3C3A" },
  ],
};

export default function RootLayout({ children }) {
  return (
    <html lang="en" className={outfit.variable} suppressHydrationWarning>
      <head>
        {/* Apply persisted theme before first paint so a reload does not flash the
            default (light) theme before the client store hydrates. Mirrors the
            zustand-persist "theme" key and the `dark` class applyTheme() sets.
            The collapsed sidebar (sidebarStore) is restored the same way. */}
        <script
          dangerouslySetInnerHTML={{
            __html: `(function(){try{var s=localStorage.getItem('theme');var t=s?(JSON.parse(s).state||{}).theme:'system';t=t||'system';var m=window.matchMedia('(prefers-color-scheme: dark)').matches;if(t==='dark'||(t==='system'&&m)){document.documentElement.classList.add('dark')}if(localStorage.getItem('sidebar')==='rail'){document.documentElement.classList.add('kz-rail')}}catch(e){}})();`,
          }}
        />
        <script
          dangerouslySetInnerHTML={{
            __html: `var d=document,r=d.documentElement,f=function(){r.classList.add('fonts-loaded')};if(d.fonts&&d.fonts.load){d.fonts.load('24px "Material Symbols Outlined"').then(f).catch(f);setTimeout(f,3000)}else{f()}`,
          }}
        />
      </head>
      <body className="font-sans antialiased">
        <ThemeProvider>
          <RuntimeI18nProvider>
            {children}
            <WelcomeScreen />
            <FarewellScreen />
          </RuntimeI18nProvider>
        </ThemeProvider>
      </body>
    </html>
  );
}
