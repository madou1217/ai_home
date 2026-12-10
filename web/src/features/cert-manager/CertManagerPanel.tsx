import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Segmented,
  Select,
  Space,
  Tag,
  message
} from 'antd';
import {
  CheckCircleOutlined,
  CloudUploadOutlined,
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  FileProtectOutlined,
  PlusOutlined,
  ReloadOutlined,
  RocketOutlined,
  SafetyCertificateOutlined
} from '@ant-design/icons';
import {
  certManagerAPI,
  type CertManagerStatusResponse,
  type ExportedCertPayload,
  type ManagedCertItem
} from './cert-manager-api';

function extractErr(err: unknown, fallback: string): string {
  if (err && typeof err === 'object') {
    const e = err as { response?: { data?: { error?: { message?: string } } }; message?: string };
    const m = e.response?.data?.error?.message;
    if (m && m.trim()) return m.trim();
    if (e.message && e.message.trim()) return e.message.trim();
  }
  return fallback;
}

function sourceBadge(source: string) {
  switch (source) {
    case 'ca_signed':
      return <Tag color="cyan">本地 CA 签发</Tag>;
    case 'self_signed':
      return <Tag color="blue">独立自签</Tag>;
    case 'imported':
      return <Tag color="purple">外部导入</Tag>;
    default:
      return <Tag>{source}</Tag>;
  }
}

export default function CertManagerPanel() {
  const [data, setData] = useState<CertManagerStatusResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [busyAction, setBusyAction] = useState('');
  const [manualTrustCmd, setManualTrustCmd] = useState('');

  // Issue form state
  const [issueMode, setIssueMode] = useState<'ca_signed' | 'self_signed'>('ca_signed');
  const [certName, setCertName] = useState('Apollo Remote Desktop');
  const [commonName, setCommonName] = useState('localhost');
  const [dnsInput, setDnsInput] = useState('localhost');
  const [ipInput, setIpInput] = useState('127.0.0.1, ::1');
  const [days, setDays] = useState<number>(365);

  // Deploy target profile
  const [deployProfileId, setDeployProfileId] = useState<string>('');

  // Import modal
  const [importOpen, setImportOpen] = useState(false);
  const [importName, setImportName] = useState('');
  const [importCertPem, setImportCertPem] = useState('');
  const [importKeyPem, setImportKeyPem] = useState('');
  const [importChainPem, setImportChainPem] = useState('');

  // Export modal
  const [exportData, setExportData] = useState<ExportedCertPayload | null>(null);

  const loadStatus = useCallback(async (silent = false) => {
    if (!silent) setLoading(true);
    try {
      const next = await certManagerAPI.getStatus();
      setData(next);
      setDeployProfileId((prev) => {
        if (prev) return prev;
        const remote = (next.servers || []).find(
          (s) => s.id !== 'local-default' && !/127\.0\.0\.1:9527|localhost:9527/i.test(s.endpoint)
        );
        return remote?.id || next.servers?.[0]?.id || '';
      });
    } catch (err) {
      if (!silent) message.error(extractErr(err, '读取证书管理状态失败'));
    } finally {
      if (!silent) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadStatus(false);
  }, [loadStatus]);

  const remoteServers = useMemo(() => {
    const list = data?.servers || [];
    const filtered = list.filter((s) => s.id !== 'local-default');
    return filtered.length > 0 ? filtered : list;
  }, [data?.servers]);

  const copyText = async (val: string, label: string) => {
    try {
      await navigator.clipboard.writeText(val);
      message.success(`已复制${label}`);
    } catch {
      message.info(`${label}：${val}`);
    }
  };

  const handleInitCA = async (force = false) => {
    setBusyAction('init_ca');
    try {
      await certManagerAPI.initCA({ commonName: 'AI Home Local Root CA', force });
      message.success(force ? '已重新生成本地 Root CA' : '本地 Root CA 已就绪');
      setManualTrustCmd('');
      await loadStatus(true);
    } catch (err) {
      message.error(extractErr(err, '初始化 Root CA 失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleTrustCA = async () => {
    setBusyAction('trust_ca');
    setManualTrustCmd('');
    try {
      const res = await certManagerAPI.trustCA();
      if (res.trusted || res.ok) {
        message.success(res.detail || '已将本地 Root CA 写入系统信任库');
      } else if (res.manualCommand) {
        setManualTrustCmd(res.manualCommand);
        message.warning(res.message || '请在终端确认系统钥匙串信任命令');
      } else {
        message.warning(res.message || '未能自动写入系统信任库');
      }
      await loadStatus(true);
    } catch (err) {
      message.error(extractErr(err, '信任 Root CA 失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleIssue = async () => {
    setBusyAction('issue');
    try {
      const dnsNames = dnsInput.split(/[\s,;]+/).map((s) => s.trim()).filter(Boolean);
      const ipAddresses = ipInput.split(/[\s,;]+/).map((s) => s.trim()).filter(Boolean);
      const res = await certManagerAPI.issueCert({
        name: certName.trim() || commonName.trim() || 'Local TLS Cert',
        mode: issueMode,
        commonName: commonName.trim() || 'localhost',
        dnsNames,
        ipAddresses,
        days: days || 365
      });
      if (res.ok) {
        message.success(`已签发证书：${res.cert.name}`);
        await loadStatus(true);
      }
    } catch (err) {
      message.error(extractErr(err, '签发证书失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleImport = async () => {
    if (!importCertPem.trim()) {
      message.warning('请先粘贴 PEM 格式证书内容');
      return;
    }
    setBusyAction('import');
    try {
      const res = await certManagerAPI.importCert({
        name: importName.trim(),
        certPem: importCertPem,
        keyPem: importKeyPem,
        chainPem: importChainPem
      });
      if (res.ok) {
        message.success(`已导入外部证书：${res.cert.name}`);
        setImportOpen(false);
        setImportName('');
        setImportCertPem('');
        setImportKeyPem('');
        setImportChainPem('');
        await loadStatus(true);
      }
    } catch (err) {
      message.error(extractErr(err, '导入证书失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleDeployApollo = async (cert: ManagedCertItem) => {
    if (!cert.hasPrivateKey) {
      message.warning('该证书不含私钥，无法部署为服务端 HTTPS 证书');
      return;
    }
    setBusyAction(`deploy:${cert.id}`);
    try {
      const res = await certManagerAPI.deployRemoteDesktop(cert.id, deployProfileId || undefined);
      message.success(`已部署证书到 ${res.target} 的 Apollo（47990/47984 已生效）`);
      await loadStatus(true);
    } catch (err) {
      message.error(extractErr(err, '部署证书到 Apollo 失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleExport = async (cert: ManagedCertItem, includeKey = false) => {
    setBusyAction(`export:${cert.id}`);
    try {
      const res = await certManagerAPI.exportCert(cert.id, includeKey);
      setExportData(res);
    } catch (err) {
      message.error(extractErr(err, '导出证书失败'));
    } finally {
      setBusyAction('');
    }
  };

  const handleDelete = async (cert: ManagedCertItem) => {
    setBusyAction(`del:${cert.id}`);
    try {
      await certManagerAPI.deleteCert(cert.id);
      message.success(`已删除证书：${cert.name}`);
      await loadStatus(true);
    } catch (err) {
      message.error(extractErr(err, '删除证书失败'));
    } finally {
      setBusyAction('');
    }
  };

  const ca = data?.ca;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      {/* Local Root CA Card */}
      <div
        style={{
          border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.18))',
          borderRadius: 12,
          padding: '16px 20px',
          background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.65))'
        }}
      >
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <Space size={10} wrap>
            <SafetyCertificateOutlined style={{ fontSize: 18, color: 'var(--aih-accent, #38bdf8)' }} />
            <span style={{ fontSize: 16, fontWeight: 600 }}>证书管理 · Local Root CA & 外部证书</span>
            {data?.pluginAvailable ? (
              <Tag color="cyan">插件 {data.pluginId} 运行中</Tag>
            ) : (
              <Tag color="warning">插件 aih.cert-manager 未启用</Tag>
            )}
            {ca?.initialized && (
              <Tag color={ca.trusted ? 'success' : 'orange'} icon={ca.trusted ? <CheckCircleOutlined /> : undefined}>
                {ca.trusted ? '系统已信任 Root CA' : 'Root CA 未加入系统信任'}
              </Tag>
            )}
          </Space>
          <Space size={8}>
            <Button size="small" icon={<CloudUploadOutlined />} onClick={() => setImportOpen(true)} disabled={!data?.pluginAvailable}>
              导入外部证书
            </Button>
            <Button size="small" icon={<ReloadOutlined />} loading={loading} onClick={() => void loadStatus(false)}>
              刷新
            </Button>
          </Space>
        </div>

        {!data?.pluginAvailable && data && (
          <div style={{ marginTop: 10, fontSize: 12, color: '#fbbf24' }}>
            插件未启用（{data.error || '请在「插件与资源」启用 aih.cert-manager'}）。
          </div>
        )}

        {data?.pluginAvailable && (
          <div style={{ marginTop: 14, display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
            <div style={{ fontSize: 12, opacity: 0.85, display: 'flex', flexDirection: 'column', gap: 4 }}>
              {ca?.initialized ? (
                <>
                  <span>
                    <strong>{ca.commonName || 'AI Home Local Root CA'}</strong> · 剩余 {ca.daysRemaining ?? '-'} 天 · {ca.trustDetail}
                  </span>
                  <span style={{ fontFamily: 'monospace', opacity: 0.72 }}>
                    SHA-256: {ca.fingerprint256 || '-'}
                  </span>
                </>
              ) : (
                <span>尚未初始化本地 Root CA；初始化并信任后，签发的本地 HTTPS 证书（含 Apollo 47990）浏览器将不再报“不安全”。</span>
              )}
            </div>
            <Space size={8} wrap>
              {!ca?.initialized ? (
                <Button type="primary" loading={busyAction === 'init_ca'} onClick={() => void handleInitCA(false)}>
                  初始化本地 Root CA
                </Button>
              ) : (
                <>
                  <Button
                    type={ca.trusted ? 'default' : 'primary'}
                    loading={busyAction === 'trust_ca'}
                    onClick={() => void handleTrustCA()}
                  >
                    {ca.trusted ? '重新同步系统信任' : '一键信任到本机系统'}
                  </Button>
                  <Button
                    icon={<DownloadOutlined />}
                    onClick={() => window.open(certManagerAPI.downloadCAUrl(), '_blank', 'noopener,noreferrer')}
                  >
                    下载 CA (.crt)
                  </Button>
                  <Popconfirm
                    title="重建 Root CA 会使旧 CA 签发的叶子证书不再被新 CA 信任，确定重建？"
                    onConfirm={() => void handleInitCA(true)}
                  >
                    <Button size="small" danger loading={busyAction === 'init_ca'}>
                      重建 CA
                    </Button>
                  </Popconfirm>
                </>
              )}
            </Space>
          </div>
        )}

        {manualTrustCmd && (
          <div
            style={{
              marginTop: 10,
              padding: '8px 12px',
              borderRadius: 8,
              border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.22))',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 10,
              flexWrap: 'wrap',
              fontSize: 12
            }}
          >
            <code style={{ wordBreak: 'break-all' }}>{manualTrustCmd}</code>
            <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(manualTrustCmd, '系统信任命令')}>
              复制命令在终端执行
            </Button>
          </div>
        )}
      </div>

      {/* Issue Certificate Card */}
      {data?.pluginAvailable && (
        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 12,
            padding: '14px 18px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.55))',
            display: 'flex',
            flexDirection: 'column',
            gap: 12
          }}
        >
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <Space size={8}>
              <PlusOutlined style={{ color: 'var(--aih-accent, #38bdf8)' }} />
              <span style={{ fontWeight: 600, fontSize: 13 }}>签发新证书（支持 CA 签发 / 独立自签 · RFC 5280 SAN）</span>
            </Space>
            <Space size={8} wrap>
              <Segmented
                size="small"
                value={issueMode}
                onChange={(v) => setIssueMode(v as 'ca_signed' | 'self_signed')}
                options={[
                  { label: '本地 CA 签发（推荐）', value: 'ca_signed' },
                  { label: '独立自签', value: 'self_signed' }
                ]}
              />
              <Button
                size="small"
                onClick={() => {
                  setIssueMode('ca_signed');
                  setCertName('Apollo Remote Desktop (127.0.0.1)');
                  setCommonName('localhost');
                  setDnsInput('localhost');
                  setIpInput('127.0.0.1, ::1');
                  setDays(365);
                }}
              >
                填入 Apollo 模板
              </Button>
            </Space>
          </div>

          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: 10 }}>
            <div>
              <div style={{ fontSize: 11, opacity: 0.72, marginBottom: 4 }}>证书名称</div>
              <Input size="small" value={certName} onChange={(e) => setCertName(e.target.value)} placeholder="如 Apollo Remote Desktop" />
            </div>
            <div>
              <div style={{ fontSize: 11, opacity: 0.72, marginBottom: 4 }}>主域名 (CN)</div>
              <Input size="small" value={commonName} onChange={(e) => setCommonName(e.target.value)} placeholder="localhost" />
            </div>
            <div>
              <div style={{ fontSize: 11, opacity: 0.72, marginBottom: 4 }}>DNS SAN（逗号分隔）</div>
              <Input size="small" value={dnsInput} onChange={(e) => setDnsInput(e.target.value)} placeholder="localhost, dev.local" />
            </div>
            <div>
              <div style={{ fontSize: 11, opacity: 0.72, marginBottom: 4 }}>IP SAN（逗号分隔）</div>
              <Input size="small" value={ipInput} onChange={(e) => setIpInput(e.target.value)} placeholder="127.0.0.1, ::1" />
            </div>
            <div>
              <div style={{ fontSize: 11, opacity: 0.72, marginBottom: 4 }}>有效天数（CA 签发 ≤ 397）</div>
              <Space.Compact style={{ width: '100%' }}>
                <InputNumber
                  size="small"
                  min={1}
                  max={issueMode === 'ca_signed' ? 397 : 3650}
                  value={days}
                  onChange={(v) => setDays(Number(v) || 365)}
                  style={{ width: '100%' }}
                />
                <Button size="small" type="primary" loading={busyAction === 'issue'} onClick={() => void handleIssue()}>
                  签发
                </Button>
              </Space.Compact>
            </div>
          </div>
        </div>
      )}

      {/* Managed Certificates List */}
      {data?.pluginAvailable && (
        <div
          style={{
            border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.16))',
            borderRadius: 12,
            padding: '14px 18px',
            background: 'var(--aih-surface-card, rgba(11, 20, 34, 0.55))',
            display: 'flex',
            flexDirection: 'column',
            gap: 12
          }}
        >
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
            <Space size={8}>
              <FileProtectOutlined style={{ color: 'var(--aih-accent, #38bdf8)' }} />
              <span style={{ fontWeight: 600, fontSize: 13 }}>已托管证书 ({data.certs.length})</span>
            </Space>
            <Space size={8} wrap>
              <span style={{ fontSize: 12, opacity: 0.72 }}>一键部署目标：</span>
              <Select
                size="small"
                style={{ minWidth: 230 }}
                value={deployProfileId || undefined}
                onChange={setDeployProfileId}
                options={remoteServers.map((s) => ({ value: s.id, label: s.label }))}
              />
            </Space>
          </div>

          {data.certs.length === 0 ? (
            <div style={{ fontSize: 12, opacity: 0.65, padding: '8px 0' }}>
              暂无托管证书。点击上方「签发」即可生成浏览器受信任的本地证书，或点击右上角「导入外部证书」。
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {data.certs.map((cert) => (
                <div
                  key={cert.id}
                  style={{
                    border: '1px solid var(--aih-border-subtle, rgba(120, 210, 255, 0.14))',
                    borderRadius: 10,
                    padding: '10px 14px',
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    gap: 12,
                    flexWrap: 'wrap'
                  }}
                >
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4, minWidth: 260 }}>
                    <Space size={6} wrap>
                      <span style={{ fontWeight: 600, fontSize: 13 }}>{cert.name}</span>
                      {sourceBadge(cert.source)}
                      <Tag color={cert.daysRemaining > 30 ? 'green' : cert.daysRemaining > 0 ? 'orange' : 'red'}>
                        剩余 {cert.daysRemaining} 天
                      </Tag>
                      {cert.deployedTargets?.map((t) => (
                        <Tag key={t} color="geekblue">已部署: {t}</Tag>
                      ))}
                    </Space>
                    <div style={{ fontSize: 12, opacity: 0.78 }}>
                      SAN: {cert.subjectAltName || cert.commonName || '-'} · 签发者: {cert.issuerCN || '-'}
                    </div>
                    <div style={{ fontSize: 11, fontFamily: 'monospace', opacity: 0.62 }}>
                      SHA-256: {cert.fingerprint256}
                    </div>
                  </div>
                  <Space size={6} wrap>
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      icon={<RocketOutlined />}
                      disabled={!cert.hasPrivateKey}
                      loading={busyAction === `deploy:${cert.id}`}
                      onClick={() => void handleDeployApollo(cert)}
                    >
                      部署到 Apollo
                    </Button>
                    <Button
                      size="small"
                      icon={<DownloadOutlined />}
                      loading={busyAction === `export:${cert.id}`}
                      onClick={() => void handleExport(cert, true)}
                    >
                      查看 PEM
                    </Button>
                    <Popconfirm title={`确认删除证书「${cert.name}」？`} onConfirm={() => void handleDelete(cert)}>
                      <Button size="small" danger icon={<DeleteOutlined />} loading={busyAction === `del:${cert.id}`} />
                    </Popconfirm>
                  </Space>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Import External Cert Modal */}
      <Modal
        title="导入外部证书 (PEM)"
        open={importOpen}
        onCancel={() => setImportOpen(false)}
        onOk={() => void handleImport()}
        confirmLoading={busyAction === 'import'}
        okText="校验并导入"
        width={640}
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <Input placeholder="证书名称（如 *.example.com 阿里云证书）" value={importName} onChange={(e) => setImportName(e.target.value)} />
          <Input.TextArea
            rows={5}
            placeholder="-----BEGIN CERTIFICATE----- ..."
            value={importCertPem}
            onChange={(e) => setImportCertPem(e.target.value)}
            style={{ fontFamily: 'monospace', fontSize: 12 }}
          />
          <Input.TextArea
            rows={5}
            placeholder="私钥（可选，部署到 HTTPS 服务时必填）：-----BEGIN PRIVATE KEY----- ..."
            value={importKeyPem}
            onChange={(e) => setImportKeyPem(e.target.value)}
            style={{ fontFamily: 'monospace', fontSize: 12 }}
          />
          <Input.TextArea
            rows={3}
            placeholder="中间证书链（可选）"
            value={importChainPem}
            onChange={(e) => setImportChainPem(e.target.value)}
            style={{ fontFamily: 'monospace', fontSize: 12 }}
          />
        </div>
      </Modal>

      {/* Export / Inspect PEM Modal */}
      <Modal
        title={`证书 PEM · ${exportData?.id || ''}`}
        open={!!exportData}
        onCancel={() => setExportData(null)}
        footer={null}
        width={680}
      >
        {exportData && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <div style={{ fontSize: 12, opacity: 0.78 }}>
              本地文件路径：<code>{exportData.certPath}</code>
              {exportData.keyPath ? <> · 私钥：<code>{exportData.keyPath}</code></> : null}
            </div>
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                <span style={{ fontSize: 12, fontWeight: 600 }}>Fullchain PEM</span>
                <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(exportData.fullchainPem, '证书 PEM')}>
                  复制证书
                </Button>
              </div>
              <Input.TextArea readOnly rows={6} value={exportData.fullchainPem} style={{ fontFamily: 'monospace', fontSize: 11 }} />
            </div>
            {exportData.keyPem && (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                  <span style={{ fontSize: 12, fontWeight: 600 }}>Private Key PEM</span>
                  <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(exportData.keyPem || '', '私钥 PEM')}>
                    复制私钥
                  </Button>
                </div>
                <Input.TextArea readOnly rows={5} value={exportData.keyPem} style={{ fontFamily: 'monospace', fontSize: 11 }} />
              </div>
            )}
          </div>
        )}
      </Modal>
    </div>
  );
}
