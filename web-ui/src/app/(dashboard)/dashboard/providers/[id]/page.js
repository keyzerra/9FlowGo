import PageClient from "./PageClient";

// 9FlowGo: static export. Ids that are only known at run time are exported
// once as "__"; the Go server answers every real id with that page.
export const dynamicParams = false;

export function generateStaticParams() {
  return [{ id: "__" }];
}

export default function ProviderDetailPage() {
  return <PageClient />;
}
