// 9FlowGo: the Go server redirects "/" to /dashboard (or /login) before this
// page is reached; this is only the fallback for a direct visit to the file.
export default function InitPage() {
  return (
    <meta httpEquiv="refresh" content="0; url=/dashboard/" />
  );
}
