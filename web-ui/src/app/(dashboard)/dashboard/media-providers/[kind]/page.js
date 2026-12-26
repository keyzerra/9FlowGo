import { MEDIA_PROVIDER_KINDS } from "@/shared/constants/providers";
import PageClient from "./PageClient";

// 9FlowGo: static export. Ids that are only known at run time are exported
// once as "__"; the Go server answers every real id with that page.
export const dynamicParams = false;

export function generateStaticParams() {
  return MEDIA_PROVIDER_KINDS.map((k) => ({ kind: k.id }));
}

export default function MediaProviderKindPage() {
  return <PageClient />;
}
