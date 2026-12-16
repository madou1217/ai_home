import { useSearchParams } from 'react-router-dom';
import SessionOffice from '@/features/session-office/SessionOffice';

export default function TerminalSessions() {
  const [params] = useSearchParams();
  const room = params.get('room')?.trim();
  const session = params.get('session')?.trim();
  return <SessionOffice key={JSON.stringify([room, session])} defaultRoomKey={room} defaultSessionKey={session} />;
}
