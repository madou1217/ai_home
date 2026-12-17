import { useSearchParams } from 'react-router-dom';
import SessionWindows from '@/features/session-windows/SessionWindows';
import { useActiveDeviceScope } from '@/hooks/use-device-operation-scope';

export default function TerminalSessions() {
  const [params] = useSearchParams();
  const scope = useActiveDeviceScope();
  const session = params.get('session')?.trim();
  return <SessionWindows key={JSON.stringify([scope, session])} focusSessionKey={session} />;
}
