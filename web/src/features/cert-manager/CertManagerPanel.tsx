import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Card,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Segmented,
  Select,
  Space,
  Tag,
  Typography,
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
import Button from '@/components/ui/AppButton';
import InlineNote from '@/components/ui/InlineNote';
import SettingStatusTag from '@/components/ui/SettingStatusTag';
import {
  certManagerAPI,
  type CertManagerStatusResponse,
  type ExportedCertPayload,
  type ManagedCertItem
} from './cert-manager-api';
import './CertManagerPanel.css';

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
      return <Tag bordered={false} color="processing">本地 CA 签发</Tag>;
    case 'self_signed':
      return <Tag bordered={false} color="blue">独立自签</Tag>;
    case 'imported':
      return <Tag bordered={false} color="purple">外部导入</Tag>;
    default:
      return <Tag bordered={false}>{source}</Tag>;
  }
}

export default function CertManagerPanel() {
  const [data, setData] = useState<CertManagerStatusResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [busyAction, setBusyAction] = useState('');
  const [manualTrustCmd, setManualTrustCmd] = useState('');

  const [issueMode, setIssueMode] = useState<'ca_signed' | 'self_signed'>('ca_signed');
  const [certName, setCertName] = useState('Apollo Remote Desktop');
  const [commonName, setCommonName] = useState('localhost');
  const [dnsInput, setDnsInput] = useState('localhost');
  const [ipInput, setIpInput] = useState('127.0.0.1, ::1');
  const [days, setDays] = useState<number>(365);

  const [deployProfileId, setDeployProfileId] = useState<string>('');

  const [importOpen, setImportOpen] = useState(false);
  const [importName, setImportName] = useState('');
  const [importCertPem, setImportCertPem] = useState('');
  const [importKeyPem, setImportKeyPem] = useState('');
  const [importChainPem, setImportChainPem] = useState('');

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
    const filtered = list.filter(
      (s) => s.id !== 'local-default' && !/127\.0\.0\.1:9527|localhost:9527/i.test(s.endpoint)
    );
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
      message.success(`已部署证书到 ${res.target} 的 Apollo（47990 / 47984 已生效）`);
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
    <section className="toolkit-page toolkit-domain-panel cert-manager-panel" aria-labelledby="toolkit-cert-manager">
      <header className="toolkit-panel-header">
        <div>
          <div className="toolkit-panel-kicker">CERTIFICATE MANAGER · LOCAL CA &amp; EXTERNAL PEM</div>
          <h2 id="toolkit-cert-manager">证书管理</h2>
          <Typography.Text type="secondary">
            由插件 <code>aih.cert-manager</code> 提供本地 Root CA、RFC 5280 SAN 自签 / CA 签发、外部 PEM 证书导入与一键部署到远端 Apollo。
          </Typography.Text>
        </div>
        <Space size={8} wrap className="cert-manager-header-actions">
          <SettingStatusTag
            status={data?.pluginAvailable ? 'applied' : 'dirty'}
            label={data?.pluginAvailable ? '插件运行中' : '插件未启用'}
            compact
          />
          <Button icon={<CloudUploadOutlined />} onClick={() => setImportOpen(true)} disabled={!data?.pluginAvailable}>
            导入外部证书
          </Button>
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void loadStatus(false)}>
            刷新
          </Button>
        </Space>
      </header>

      {!data?.pluginAvailable && data ? (
        <InlineNote tone="warning">
          插件未启用（{data.error || '请在「插件与资源」启用 aih.cert-manager'}）。
        </InlineNote>
      ) : null}

      {data?.pluginAvailable ? (
        <>
          <Card
            size="small"
            title={
              <Space>
                <SafetyCertificateOutlined />
                <strong>本地 Root CA</strong>
              </Space>
            }
            extra={
              ca?.initialized ? (
                <Tag
                  bordered={false}
                  color={ca.trusted ? 'success' : 'warning'}
                  icon={ca.trusted ? <CheckCircleOutlined /> : undefined}
                >
                  {ca.trusted ? '系统已信任 Root CA' : '未加入系统信任'}
                </Tag>
              ) : (
                <Tag bordered={false}>未初始化</Tag>
              )
            }
          >
            <Space direction="vertical" size={10} style={{ width: '100%' }}>
              <div className="cert-manager-ca-row">
                <div className="cert-manager-meta">
                  {ca?.initialized ? (
                    <>
                      <span>
                        <strong>{ca.commonName || 'AI Home Local Root CA'}</strong> · 剩余 {ca.daysRemaining ?? '-'} 天 · {ca.trustDetail}
                      </span>
                      <span className="cert-manager-mono">SHA-256: {ca.fingerprint256 || '-'}</span>
                    </>
                  ) : (
                    <Typography.Text type="secondary">
                      尚未初始化本地 Root CA；初始化并信任后，签发的本地 HTTPS 证书（含 Apollo 47990）浏览器将绿锁受信任。
                    </Typography.Text>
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

              {manualTrustCmd ? (
                <div className="cert-manager-command">
                  <code>{manualTrustCmd}</code>
                  <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(manualTrustCmd, '系统信任命令')}>
                    复制命令
                  </Button>
                </div>
              ) : null}
            </Space>
          </Card>

          <Card
            size="small"
            title={
              <Space>
                <PlusOutlined />
                <strong>签发新证书</strong>
              </Space>
            }
            extra={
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
            }
          >
            <div className="cert-manager-form-grid">
              <label className="cert-manager-field cert-manager-field--span-2">
                <span>证书名称</span>
                <Input size="small" value={certName} onChange={(e) => setCertName(e.target.value)} placeholder="如 Apollo Remote Desktop" />
              </label>
              <label className="cert-manager-field cert-manager-field--span-2">
                <span>主域名 (CN)</span>
                <Input size="small" value={commonName} onChange={(e) => setCommonName(e.target.value)} placeholder="localhost" />
              </label>
              <label className="cert-manager-field cert-manager-field--span-2">
                <span>有效天数（CA 签发 ≤ 397）</span>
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
              </label>
              <label className="cert-manager-field cert-manager-field--span-3">
                <span>DNS SAN（逗号分隔）</span>
                <Input size="small" value={dnsInput} onChange={(e) => setDnsInput(e.target.value)} placeholder="localhost, dev.local" />
              </label>
              <label className="cert-manager-field cert-manager-field--span-3">
                <span>IP SAN（逗号分隔）</span>
                <Input size="small" value={ipInput} onChange={(e) => setIpInput(e.target.value)} placeholder="127.0.0.1, ::1" />
              </label>
            </div>
          </Card>

          <Card
            size="small"
            title={
              <Space>
                <FileProtectOutlined />
                <strong>已托管证书 ({data.certs.length})</strong>
              </Space>
            }
            extra={
              <Space size={6} wrap>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>部署目标</Typography.Text>
                <Select
                  size="small"
                  style={{ minWidth: 220 }}
                  value={deployProfileId || undefined}
                  onChange={setDeployProfileId}
                  options={remoteServers.map((s) => ({ value: s.id, label: s.label }))}
                />
              </Space>
            }
          >
            {data.certs.length === 0 ? (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                暂无托管证书。点击上方「签发」生成浏览器受信任的本地证书，或点击右上角「导入外部证书」。
              </Typography.Text>
            ) : (
              <Space direction="vertical" size={10} style={{ width: '100%' }}>
                {data.certs.map((cert) => (
                  <div key={cert.id} className="cert-manager-item">
                    <div className="cert-manager-item-info">
                      <Space size={6} wrap>
                        <span className="cert-manager-item-name">{cert.name}</span>
                        {sourceBadge(cert.source)}
                        <Tag bordered={false} color={cert.daysRemaining > 30 ? 'success' : cert.daysRemaining > 0 ? 'warning' : 'error'}>
                          剩余 {cert.daysRemaining} 天
                        </Tag>
                        {cert.deployedTargets?.map((t) => (
                          <Tag key={t} bordered={false} color="geekblue">已部署: {t}</Tag>
                        ))}
                      </Space>
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        SAN: {cert.subjectAltName || cert.commonName || '-'} · 签发者: {cert.issuerCN || '-'}
                      </Typography.Text>
                      <span className="cert-manager-mono">SHA-256: {cert.fingerprint256}</span>
                    </div>
                    <Space size={6} wrap>
                      <Button
                        size="small"
                        type="primary"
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
              </Space>
            )}
          </Card>
        </>
      ) : null}

      <Modal
        title="导入外部证书 (PEM)"
        open={importOpen}
        onCancel={() => setImportOpen(false)}
        onOk={() => void handleImport()}
        confirmLoading={busyAction === 'import'}
        okText="校验并导入"
        width={640}
      >
        <Space direction="vertical" size={10} style={{ width: '100%' }}>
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
        </Space>
      </Modal>

      <Modal
        title={`证书 PEM · ${exportData?.id || ''}`}
        open={!!exportData}
        onCancel={() => setExportData(null)}
        footer={null}
        width={680}
      >
        {exportData ? (
          <Space direction="vertical" size={12} style={{ width: '100%' }}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              本地文件路径：<code>{exportData.certPath}</code>
              {exportData.keyPath ? <> · 私钥：<code>{exportData.keyPath}</code></> : null}
            </Typography.Text>
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                <Typography.Text strong style={{ fontSize: 12 }}>Fullchain PEM</Typography.Text>
                <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(exportData.fullchainPem, '证书 PEM')}>
                  复制证书
                </Button>
              </div>
              <Input.TextArea readOnly rows={6} value={exportData.fullchainPem} style={{ fontFamily: 'monospace', fontSize: 11 }} />
            </div>
            {exportData.keyPem ? (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 4 }}>
                  <Typography.Text strong style={{ fontSize: 12 }}>Private Key PEM</Typography.Text>
                  <Button size="small" icon={<CopyOutlined />} onClick={() => void copyText(exportData.keyPem || '', '私钥 PEM')}>
                    复制私钥
                  </Button>
                </div>
                <Input.TextArea readOnly rows={5} value={exportData.keyPem} style={{ fontFamily: 'monospace', fontSize: 11 }} />
              </div>
            ) : null}
          </Space>
        ) : null}
      </Modal>
    </section>
  );
}
