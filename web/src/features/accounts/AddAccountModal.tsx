import { Form, Input, Modal, Radio, Select, Space, Switch, Tag } from 'antd';
import Button from '@/components/ui/AppButton';
import ProviderIcon from '@/components/chat/ProviderIcon';
import FormSurfaceField, { useFormSubmitTransitionGuard } from '@/components/ui/FormSurfaceField';
import { InlineNote } from '@/components/ui/InlineNote';
import Reveal from '@/components/ui/Reveal';
import { resolveOrderedDirection, useSurfaceSwitch } from '@/hooks/use-surface-switch';
import { flushActiveTransitionSync } from '@/services/view-transition';
import {
  PROVIDER_AUTH_OPTIONS,
  getProviderMeta,
  getProviderSiteLabel,
  providerFamilies,
} from '@/providers/catalog';
import type { Provider } from '@/types';
import { getAuthOptionValue, splitAuthOptionValue } from '@/features/accounts/auth-option-value';
import { KiroLoginMethodChoice, type KiroLoginProvider } from '@/features/accounts/KiroLoginMethodChoice';
import './account-overlays.css';

interface AddAccountModalProps {
  open: boolean;
  form: ReturnType<typeof Form.useForm>[0];
  submitting: boolean;
  onSubmit: (values: any) => void;
  onCancel: () => void;
  /**
   * 从本机登录态直接建账号（不走登录任务）。非 null 时渲染一行紧凑入口；
   * 该不该给由服务端认证来源链决定（来源可用 + 能直接提交），弹窗不判断 provider 名。
   */
  localImport?: {
    sourceId: string;
    description: string;
    submitting: boolean;
    onImport: () => void;
  } | null;
  /** 外部账号插件提供的交互登录入口（account.login）。 */
  pluginLogin?: {
    sourceId: string;
    description: string;
    submitting: boolean;
    onLogin: () => void;
  } | null;
}

export function AddAccountModal({
  open,
  form,
  submitting,
  onSubmit,
  onCancel,
  localImport,
  pluginLogin
}: AddAccountModalProps) {
  const selectedProvider = Form.useWatch('provider', form) as Provider | undefined;
  const selectedAuth = splitAuthOptionValue(Form.useWatch('authMode', form));
  const selectedAuthMode = selectedAuth.authMode;
  const kiroLoginProvider = Form.useWatch('kiroLoginProvider', form) as KiroLoginProvider | undefined;
  // 声明了 apiKeyProfile 的 Provider（当前是 ZCode）在 API Key 模式下可以指定
  // 客户端 personal provider 的协议与模型；选项全部来自 Provider 合同。
  const apiKeyProfile = selectedProvider ? getProviderMeta(selectedProvider).apiKeyProfile : undefined;
  const watchedProtocol = Form.useWatch('protocol', form) as string | undefined;
  const effectiveProtocol = apiKeyProfile
    ? apiKeyProfile.protocols.find((protocol) => protocol.id === (watchedProtocol || apiKeyProfile.defaultProtocol))
    : undefined;
  const apiKeyBaseURLRequired = Boolean(
    apiKeyProfile && selectedAuthMode === 'api-key' && effectiveProtocol && !effectiveProtocol.defaultBaseUrl,
  );
  useFormSubmitTransitionGuard(form);
  const { surfaceRef: authStepSurfaceRef, switchSurface: switchAuthStepSurface } = useSurfaceSwitch<HTMLDivElement>();
  const providerAuthOptions = selectedProvider
    ? (PROVIDER_AUTH_OPTIONS[selectedProvider] || [])
    : [];
  // kiro 的「OAuth 登录」不预选任何账号体系：Builder ID / Google / GitHub 由用户点选，
  // 点选之前不发授权请求（旧行为默认走 Builder ID，见 core/providers/builtins.go）。
  const needsKiroLoginMethod = selectedProvider === 'kiro' && selectedAuthMode === 'oauth-device';
  // 「没有选择就不给确定」：必填项没填时按钮直接 disabled，而不是让用户点了再看红字。
  const okDisabled = !selectedProvider
    || !selectedAuthMode
    || (needsKiroLoginMethod && !kiroLoginProvider);

  return (
    <Modal
      title="添加新账号"
      open={open}
      onOk={() => {
        flushActiveTransitionSync();
        const liveProvider = form.getFieldValue('provider') as Provider | undefined;
        const liveAuthMode = splitAuthOptionValue(form.getFieldValue('authMode')).authMode;
        const liveKiroProvider = form.getFieldValue('kiroLoginProvider') as KiroLoginProvider | undefined;
        if (
          !liveProvider
          || !liveAuthMode
          || (liveProvider === 'kiro' && liveAuthMode === 'oauth-device' && !liveKiroProvider)
        ) {
          return;
        }
        form.submit();
      }}
      onCancel={onCancel}
      confirmLoading={submitting}
      okButtonProps={{ disabled: okDisabled }}
      okText="确定"
      cancelText="取消"
      width={600}
    >
      <Form
        form={form}
        layout="vertical"
        onFinish={onSubmit}
      >
        <Form.Item
          name="provider"
          label="供应商"
          rules={[{ required: true, message: '请选择供应商' }]}
        >
          {/* 多站点产品（qoder / codebuddy / workbuddy）合并成一个分组，站点是组内
              的二级选项——因为国内站与国际站账号体系不互通，必须由用户显式选站点；
              表单值始终是真实 Provider ID，提交链路不因合并而改变。 */}
          <FormSurfaceField
            onBeforeFieldCommit={(commit) => {
              switchAuthStepSurface(commit);
            }}
          >
            <Select placeholder="选择供应商" size="large">
              {providerFamilies.map((group) => (group.multiSite ? (
                <Select.OptGroup key={group.family} label={group.label}>
                  {group.providers.map((entry) => (
                    <Select.Option key={entry.id} value={entry.id}>
                      <Space align="center">
                        <ProviderIcon provider={entry.id} size={18} />
                        <span>{group.label}</span>
                        <Tag bordered={false} style={{ marginInlineEnd: 0 }}>
                          {getProviderSiteLabel(entry.site)}
                        </Tag>
                      </Space>
                    </Select.Option>
                  ))}
                </Select.OptGroup>
              ) : (
                <Select.Option key={group.providers[0].id} value={group.providers[0].id}>
                  <Space align="center">
                    <ProviderIcon provider={group.providers[0].id} size={18} />
                    <span>{group.label}</span>
                  </Space>
                </Select.Option>
              )))}
            </Select>
          </FormSurfaceField>
        </Form.Item>

        <Reveal open={Boolean(selectedProvider)}>
          <Form.Item
            name="authMode"
            label="认证方式"
            rules={selectedProvider ? [{ required: true, message: '请选择认证方式' }] : []}
          >
            <FormSurfaceField
              onBeforeFieldCommit={(commit, rawEvent) => {
                const nextVal = String((rawEvent as { target?: { value?: unknown } } | null)?.target?.value || '');
                const currentVal = String(form.getFieldValue('authMode') || '');
                const authOrder = providerAuthOptions.map((option) => getAuthOptionValue(option));
                switchAuthStepSurface(commit, {
                  slot: 'authMode',
                  current: currentVal,
                  next: nextVal,
                  direction: nextVal ? resolveOrderedDirection(authOrder, currentVal, nextVal) : 'neutral',
                });
              }}
            >
              <Radio.Group size="large" className="aih-choice-tiles">
                <Space direction="vertical">
                  {providerAuthOptions.map((option) => (
                    <Radio
                      key={getAuthOptionValue(option)}
                      value={getAuthOptionValue(option)}
                      disabled={Boolean(option.disabled)}
                    >
                      <Space direction="vertical" size={0}>
                        <Space align="center" size={6}>
                          <span className="aih-choice-tile-title">{option.label}</span>
                          {option.disabled && (
                            <Tag color="default" bordered={false} style={{ marginInlineEnd: 0 }}>
                              已停用
                            </Tag>
                          )}
                        </Space>
                        <span className="aih-choice-tile-desc">
                          {option.disabledReason || option.description}
                        </span>
                      </Space>
                    </Radio>
                  ))}
                </Space>
              </Radio.Group>
            </FormSurfaceField>
          </Form.Item>
        </Reveal>

        <Reveal open={needsKiroLoginMethod}>
          <Form.Item
            name="kiroLoginProvider"
            label="登录方式"
            rules={needsKiroLoginMethod ? [{ required: true, message: '请选择登录方式（Builder ID / Google / GitHub）' }] : []}
            extra="三种方式都是设备码授权：选定后点「确定」才会获取授权链接。"
          >
            <KiroLoginMethodChoice disabled={submitting} />
          </Form.Item>
        </Reveal>

        <Reveal open={Boolean(localImport)}>
          {localImport ? (
            <div style={{ marginBottom: 16 }}>
              <Space size={8} align="center" wrap>
                <Button size="small" loading={localImport.submitting} onClick={localImport.onImport}>
                  从本机导入
                </Button>
                <span className="aih-overlay-hint">
                  {localImport.description || '本机已检测到该客户端的登录态，可直接建账号'}
                </span>
              </Space>
            </div>
          ) : null}
        </Reveal>

        <Reveal open={Boolean(pluginLogin)}>
          {pluginLogin ? (
            <div style={{ marginBottom: 16 }}>
              <Space size={8} align="center" wrap>
                <Button size="small" loading={pluginLogin.submitting} onClick={pluginLogin.onLogin}>
                  插件登录
                </Button>
                <span className="aih-overlay-hint">
                  {pluginLogin.description || '该供应商由外部账号插件提供登录流程'}
                </span>
              </Space>
            </div>
          ) : null}
        </Reveal>

        {/* 认证凭据区域采用单树预提交切换，避免 api-key 与 vertex-ai 的同名 Form.Item 同时挂载冲突 */}
        <div ref={authStepSurfaceRef}>
        {selectedAuthMode === 'api-key' || selectedAuthMode === 'auth-token' ? (
          <>
            <Form.Item
              name="apiKey"
              label={
                selectedAuthMode === 'auth-token'
                  ? 'Auth Token'
                  : selectedProvider === 'gemini'
                  ? 'Gemini API Key'
                  : selectedProvider === 'opencode'
                  ? 'OpenCode API Key'
                  : '密钥'
              }
              rules={[{ required: true, message: '请输入密钥' }]}
              help={
                selectedProvider === 'gemini'
                  ? '填入 Google AI Studio 获取的 GEMINI_API_KEY 或 GOOGLE_API_KEY'
                  : selectedProvider === 'opencode'
                  ? '填入 https://opencode.ai/auth 获取的 API Key'
                  : undefined
              }
            >
              <Input.Password
                autoComplete="new-password"
                placeholder={selectedProvider === 'opencode' ? 'sk-...' : '请输入密钥'}
                size="large"
              />
            </Form.Item>

            {selectedProvider !== 'gemini' && (
              <Form.Item
                name="baseUrl"
                label={apiKeyBaseURLRequired ? '接口地址' : '接口地址（可选）'}
                rules={apiKeyBaseURLRequired
                  ? [{ required: true, message: '所选协议没有默认接入点，请填写接口地址' }]
                  : []}
                help={
                  selectedProvider === 'opencode'
                    ? '默认使用 OpenCode Go 端点 https://opencode.ai/zen/go/v1，支持全量 Zen / Go 模型；亦可指定 Zen 端点 https://opencode.ai/zen/v1 或自定义反代'
                    : apiKeyProfile
                    ? '选择 OpenAI / Google 等协议时填写对应的兼容接入点（例如 OpenAI Chat Completions 的 https://api.example.com/v1）；Anthropic Messages 可留空使用默认地址。'
                    : '用于中转服务或自定义网关'
                }
              >
                <Input
                  placeholder={selectedProvider === 'opencode' ? 'https://opencode.ai/zen/go/v1' : 'https://api.example.com'}
                  size="large"
                />
              </Form.Item>
            )}

            {selectedAuthMode === 'api-key' && apiKeyProfile ? (
              <>
                <Form.Item
                  name="protocol"
                  label="协议"
                  extra={`默认使用 ${apiKeyProfile.protocols.find((protocol) => protocol.id === apiKeyProfile.defaultProtocol)?.label || apiKeyProfile.defaultProtocol}；协议会写入客户端的个人 provider 配置。`}
                >
                  <Select
                    size="large"
                    allowClear
                    placeholder={apiKeyProfile.protocols.find((protocol) => protocol.id === apiKeyProfile.defaultProtocol)?.label}
                    options={apiKeyProfile.protocols.map((protocol) => ({
                      value: protocol.id,
                      label: protocol.label,
                    }))}
                  />
                </Form.Item>
                <Form.Item
                  name="modelIds"
                  label="模型 ID（可选）"
                  extra={`逗号或换行分隔；留空使用默认模型：${apiKeyProfile.defaultModels.join('、')}。`}
                >
                  <Input.TextArea
                    autoSize={{ minRows: 2, maxRows: 4 }}
                    placeholder={apiKeyProfile.defaultModels.join(', ')}
                  />
                </Form.Item>
              </>
            ) : null}
          </>
        ) : null}

        {/* 别名选号偏好：默认参与；关掉后这个新账号不会被全局别名的自动选号拉进候选池，
            但仍可被账号位显式启动或手动选择。服务端在建账号时立即落库。 */}
        <Form.Item
          name="aliasPoolParticipates"
          label="进入别名自动选号池"
          valuePropName="checked"
          initialValue
          extra="关闭后仍可用账号位显式启动或手动选择；创建后也可在账号菜单「别名选号」里改。"
        >
          <Switch checkedChildren="参与" unCheckedChildren="不参与" />
        </Form.Item>

        {selectedAuthMode === 'desktop-profile' ? (
          <>
            <InlineNote
              tone="info"
              className="add-account-note"
              description="创建后立即拥有独立的账号资料目录与 macOS 隔离钥匙串，可同时多开多个互不干扰的桌面窗口，并在各自窗口内完成登录。"
            >
              独立多开桌面账号
            </InlineNote>
            <Form.Item
              name="displayName"
              label="账号备注名称（可选）"
              help="用于区分多个账号（例如：主力账号、工作号、测试号 2）；留空自动命名。"
            >
              <Input
                placeholder="例如：主力豆包"
                size="large"
                maxLength={64}
              />
            </Form.Item>
          </>
        ) : null}

        {selectedAuthMode === 'vertex-ai' ? (
          <>
            <InlineNote
              tone="info"
              className="add-account-note"
              description="接口地址留空 = 占位账号（等接入真实 Vertex）。填本机网关地址（如 http://127.0.0.1:9527）并用网关 API Key 作为凭据，gemini CLI 会以 Vertex 模式经网关调用池里的任意模型；以后换成真实 Vertex 只需改地址和密钥。"
            >
              Vertex AI 模式
            </InlineNote>
            <Form.Item
              name="baseUrl"
              label="Vertex 接口地址（可选）"
              help="实现了 Vertex generateContent 的宿主，例如本机网关 http://127.0.0.1:9527"
            >
              <Input placeholder="http://127.0.0.1:9527" size="large" />
            </Form.Item>
            <Form.Item
              name="projectId"
              label="GCP Project ID"
              rules={[{ required: true, message: '请输入 Google Cloud Project ID' }]}
              initialValue="vertex-placeholder-project"
            >
              <Input placeholder="例如：my-gcp-project-123456" size="large" />
            </Form.Item>

            <Form.Item
              name="location"
              label="Region / Location"
              rules={[{ required: true, message: '请输入 Region / Location' }]}
              initialValue="us-central1"
            >
              <Input placeholder="例如：us-central1" size="large" />
            </Form.Item>

            <Form.Item
              name="apiKey"
              label="Service Account 凭据 / API Key（可选）"
              help="服务账号密钥 JSON 或 Vertex API Key（可选占位）"
            >
              <Input.Password autoComplete="new-password" placeholder="可选凭据" size="large" />
            </Form.Item>
          </>
        ) : null}
        </div>
      </Form>
    </Modal>
  );
}
