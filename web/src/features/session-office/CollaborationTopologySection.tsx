import { useCallback, useEffect, useRef, useState } from 'react';
import { Button, Select, Space, Table, Tag, Tooltip, message } from 'antd';
import {
  ApartmentOutlined,
  CheckOutlined,
  ReloadOutlined
} from '@ant-design/icons';
import {
  collaborationAPI,
  type CollaborationLedgerMessage,
  type CollaborationRoomSummary,
  type CollaborationRoomTopology,
  type CollaborationTopologyEdge,
  type CollaborationTopologyNode
} from '@/services/api';

const COLLAB_POLL_MS = 6000;

function formatIsoTime(raw?: string): string {
  if (!raw) return '-';
  const parsed = Date.parse(raw);
  if (!Number.isFinite(parsed)) return raw;
  const date = new Date(parsed);
  const pad = (value: number) => String(value).padStart(2, '0');
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

function formatLease(node: CollaborationTopologyNode): string {
  if (node.nativeConnected && typeof node.leaseRemainingMs === 'number') {
    return `${(node.leaseRemainingMs / 1000).toFixed(1)}s`;
  }
  if (node.nativeSessionId) return '已过期';
  return '未绑定';
}

function statusMeta(status: string): { color: string; label: string } {
  switch (status) {
    case 'online':
      return { color: 'success', label: '在线' };
    case 'bound_expired':
      return { color: 'warning', label: '租约过期' };
    default:
      return { color: 'default', label: '空闲' };
  }
}

export interface CollaborationTopologySectionProps {
  defaultRoomId?: string;
}

export default function CollaborationTopologySection({ defaultRoomId }: CollaborationTopologySectionProps) {
  const [rooms, setRooms] = useState<CollaborationRoomSummary[]>([]);
  const [selectedRoomId, setSelectedRoomId] = useState(defaultRoomId || '');
  const activeRoomId = useRef(selectedRoomId);
  const detailRequest = useRef(0);
  const [topology, setTopology] = useState<CollaborationRoomTopology | null>(null);
  const [messages, setMessages] = useState<CollaborationLedgerMessage[]>([]);
  const [messagesTotal, setMessagesTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [detailLoading, setDetailLoading] = useState(false);
  const [ackingId, setAckingId] = useState('');
  const [roomsError, setRoomsError] = useState('');
  const [detailError, setDetailError] = useState('');

  const selectRoom = useCallback((roomId: string) => {
    if (roomId === activeRoomId.current) return;
    activeRoomId.current = roomId;
    detailRequest.current++;
    setSelectedRoomId(roomId);
    setTopology(null);
    setMessages([]);
    setMessagesTotal(0);
    setDetailError('');
    setDetailLoading(false);
    setAckingId('');
  }, []);

  const loadRoomDetail = useCallback(async (roomId: string) => {
    if (!roomId || roomId !== activeRoomId.current) return;
    const request = ++detailRequest.current;
    setDetailLoading(true);
    try {
      const [topoRes, msgRes] = await Promise.all([
        collaborationAPI.getTopology(roomId),
        collaborationAPI.listMessages(roomId, { limit: 30, offset: 0 })
      ]);
      if (request !== detailRequest.current) return;
      setTopology(topoRes.topology || null);
      setMessages(Array.isArray(msgRes.messages) ? msgRes.messages : []);
      setMessagesTotal(typeof msgRes.total === 'number' ? msgRes.total : 0);
      setDetailError('');
    } catch {
      if (request !== detailRequest.current) return;
      setDetailError('读取协作房间拓扑失败');
    }
    setDetailLoading(false);
  }, []);

  const loadRooms = useCallback(async () => {
    setLoading(true);
    try {
      const res = await collaborationAPI.listRooms();
      const nextRooms = Array.isArray(res.rooms) ? res.rooms : [];
      setRooms(nextRooms);
      setRoomsError('');
      if (!nextRooms.some((room) => room.roomId === activeRoomId.current)) {
        selectRoom(nextRooms[0]?.roomId || '');
      }
    } catch {
      setRooms([]);
      setRoomsError('协作房间目录暂不可用');
    } finally {
      setLoading(false);
    }
  }, [selectRoom]);

  useEffect(() => {
    void loadRooms();
  }, [loadRooms]);

  useEffect(() => {
    activeRoomId.current = selectedRoomId;
    if (selectedRoomId) void loadRoomDetail(selectedRoomId);
    return () => {
      detailRequest.current++;
      if (activeRoomId.current === selectedRoomId) activeRoomId.current = '';
    };
  }, [selectedRoomId, loadRoomDetail]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (document.visibilityState !== 'visible') return;
      if (selectedRoomId) {
        void loadRoomDetail(selectedRoomId);
      } else {
        void loadRooms();
      }
    }, COLLAB_POLL_MS);
    return () => window.clearInterval(timer);
  }, [loadRoomDetail, loadRooms, selectedRoomId]);

  const handleAck = async (msg: CollaborationLedgerMessage) => {
    if (!selectedRoomId || activeRoomId.current !== selectedRoomId || topology?.roomId !== selectedRoomId) return;
    setAckingId(msg.id);
    try {
      await collaborationAPI.ackMessage(selectedRoomId, msg.id);
      if (activeRoomId.current !== selectedRoomId) return;
      message.success(`已确认消息 #${msg.seq}`);
      await Promise.all([loadRoomDetail(selectedRoomId), loadRooms()]);
    } catch {
      if (activeRoomId.current === selectedRoomId) message.error('消息确认失败');
    } finally {
      setAckingId((current) => current === msg.id ? '' : current);
    }
  };

  const selectedRoom = topology?.roomId === selectedRoomId
    ? topology.summary
    : rooms.find((room) => room.roomId === selectedRoomId);
  const error = roomsError || detailError;

  return (
    <section className="collab-topology" aria-label="Agent 协作拓扑">
      <div className="collab-topology-bar">
        <Space size={8} wrap>
          <ApartmentOutlined aria-hidden="true" />
          <Select
            aria-label="选择协作房间"
            style={{ minWidth: 240 }}
            placeholder={rooms.length ? '选择协作房间' : '暂未发现协作房间'}
            value={selectedRoomId || undefined}
            options={rooms.map((room) => {
              const summary = selectedRoom?.roomId === room.roomId ? selectedRoom : room;
              return {
                value: room.roomId,
                label: `${room.roomId} · ${summary.memberCount} 成员 · ${summary.unackedMessages} 待确认`
              };
            })}
            onChange={selectRoom}
          />
          {selectedRoom ? (
            <Space size={6} wrap>
              <Tag bordered={false}>成员 {selectedRoom.memberCount}</Tag>
              <Tag bordered={false} color={selectedRoom.activeLeases > 0 ? 'success' : 'default'}>
                活跃租约 {selectedRoom.activeLeases}
              </Tag>
              <Tag bordered={false}>消息 {selectedRoom.totalMessages}</Tag>
              <Tag bordered={false} color={selectedRoom.unackedMessages > 0 ? 'warning' : 'default'}>
                待确认 {selectedRoom.unackedMessages}
              </Tag>
            </Space>
          ) : null}
        </Space>
        <Button
          icon={<ReloadOutlined />}
          loading={loading || detailLoading}
          onClick={() => {
            void loadRooms();
            if (selectedRoomId) void loadRoomDetail(selectedRoomId);
          }}
        >
          刷新拓扑
        </Button>
      </div>

      {error ? <div className="session-list-inline-error">{error}</div> : null}

      {!loading && rooms.length === 0 ? (
        <div className="session-list-empty">
          尚未发现协作房间。可通过 <code>aih collab init &lt;room-dir&gt;</code> 在 AIH 协作目录下创建房间。
        </div>
      ) : null}

      {!roomsError && topology?.roomId === selectedRoomId ? (
        <div className="collab-topology-grid">
          <div className="collab-topology-panel">
            <div className="collab-topology-panel-head">
              <h2>成员节点与原生会话绑定</h2>
              <span>{topology.nodes.length} 个成员</span>
            </div>
            <Table<CollaborationTopologyNode>
              size="small"
              rowKey="id"
              pagination={false}
              loading={detailLoading}
              dataSource={topology.nodes}
              scroll={{ x: 640 }}
              columns={[
                {
                  title: '成员',
                  dataIndex: 'name',
                  key: 'name',
                  render: (value: string, node) => (
                    <Space size={6}>
                      <strong>@{value}</strong>
                      <Tag bordered={false}>{node.harness}</Tag>
                    </Space>
                  )
                },
                {
                  title: '状态',
                  dataIndex: 'status',
                  key: 'status',
                  render: (value: string) => {
                    const meta = statusMeta(value);
                    return <Tag bordered={false} color={meta.color}>{meta.label}</Tag>;
                  }
                },
                {
                  title: '原生会话 / 租约',
                  key: 'native',
                  render: (_dom, node) => (
                    <span className="collab-mono">
                      {node.nativeSessionId ? `${node.nativeSessionId} · ${formatLease(node)}` : formatLease(node)}
                    </span>
                  )
                },
                {
                  title: '发 / 收 / 待确认',
                  key: 'traffic',
                  render: (_dom, node) => (
                    <span className="collab-mono">
                      {node.sentCount} / {node.receivedCount} / {node.unackedInbox}
                    </span>
                  )
                },
                {
                  title: '最近活跃',
                  dataIndex: 'lastSeenAt',
                  key: 'lastSeenAt',
                  render: (value?: string) => <span className="collab-mono">{formatIsoTime(value)}</span>
                }
              ]}
            />
          </div>

          <div className="collab-topology-panel">
            <div className="collab-topology-panel-head">
              <h2>消息边与 ACK 延迟</h2>
              <span>{topology.edges.length} 条链路</span>
            </div>
            <Table<CollaborationTopologyEdge>
              size="small"
              rowKey={(edge) => `${edge.from}->${edge.to}`}
              pagination={false}
              loading={detailLoading}
              dataSource={topology.edges}
              scroll={{ x: 520 }}
              columns={[
                {
                  title: '链路',
                  key: 'edge',
                  render: (_dom, edge) => (
                    <span className="collab-mono">@{edge.from} → @{edge.to}</span>
                  )
                },
                {
                  title: '消息数',
                  dataIndex: 'messageCount',
                  key: 'messageCount'
                },
                {
                  title: '待确认',
                  dataIndex: 'pendingAckCount',
                  key: 'pendingAckCount',
                  render: (count: number) => (
                    <Tag bordered={false} color={count > 0 ? 'warning' : 'success'}>
                      {count}
                    </Tag>
                  )
                },
                {
                  title: '平均 ACK 延迟',
                  dataIndex: 'avgAckLatencyMs',
                  key: 'avgAckLatencyMs',
                  render: (ms: number) => <span className="collab-mono">{ms > 0 ? `${ms} ms` : '-'}</span>
                },
                {
                  title: '最近消息',
                  dataIndex: 'lastMessageAt',
                  key: 'lastMessageAt',
                  render: (value?: string) => <span className="collab-mono">{formatIsoTime(value)}</span>
                }
              ]}
            />
          </div>

          <div className="collab-topology-panel collab-topology-panel--wide">
            <div className="collab-topology-panel-head">
              <h2>邮箱账本</h2>
              <span>最近 {messages.length} / 共 {messagesTotal} 条</span>
            </div>
            <Table<CollaborationLedgerMessage>
              size="small"
              rowKey="id"
              pagination={false}
              loading={detailLoading}
              dataSource={messages}
              scroll={{ x: 760 }}
              columns={[
                {
                  title: '#',
                  dataIndex: 'seq',
                  key: 'seq',
                  width: 60
                },
                {
                  title: '路由',
                  key: 'route',
                  width: 180,
                  render: (_dom, msg) => <span className="collab-mono">@{msg.from} → @{msg.to}</span>
                },
                {
                  title: '内容',
                  dataIndex: 'body',
                  key: 'body',
                  render: (body: string) => (
                    <Tooltip title={body}>
                      <span className="collab-msg-body">{body}</span>
                    </Tooltip>
                  )
                },
                {
                  title: 'Request ID',
                  dataIndex: 'requestId',
                  key: 'requestId',
                  width: 140,
                  render: (value: string) => <code className="collab-mono">{value}</code>
                },
                {
                  title: '状态',
                  dataIndex: 'status',
                  key: 'status',
                  width: 100,
                  render: (value: string) => (
                    <Tag bordered={false} color={value === 'acked' ? 'success' : 'warning'}>
                      {value === 'acked' ? '已确认' : '待确认'}
                    </Tag>
                  )
                },
                {
                  title: '创建时间',
                  dataIndex: 'createdAt',
                  key: 'createdAt',
                  width: 150,
                  render: (value: string) => <span className="collab-mono">{formatIsoTime(value)}</span>
                },
                {
                  title: '操作',
                  key: 'actions',
                  width: 96,
                  render: (_dom, msg) => (
                    msg.status !== 'acked' ? (
                      <Button
                        size="small"
                        type="text"
                        icon={<CheckOutlined />}
                        loading={ackingId === msg.id}
                        onClick={() => void handleAck(msg)}
                      >
                        确认
                      </Button>
                    ) : (
                      <span className="collab-mono">{formatIsoTime(msg.acknowledgedAt)}</span>
                    )
                  )
                }
              ]}
            />
          </div>
        </div>
      ) : null}
    </section>
  );
}
