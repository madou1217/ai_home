import RequestDetailsSection, { type RequestDetailsProps } from '@/features/model-usage/RequestDetailsSection';
import { HudSection } from '@/mobile/ui';

export default function UsageRequestDetails(props: RequestDetailsProps) {
  return <HudSection title="请求明细" code="REQ"><RequestDetailsSection {...props} compact /></HudSection>;
}
