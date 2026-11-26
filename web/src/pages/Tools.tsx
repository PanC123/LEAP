/**
 * 工具配置页：集中管理 Maven 等压测工具的录制/执行环境。
 *
 * 页面按工具分卡片，目前只有 Maven；后续 Npm、Python 等工具可直接在
 * `tools-grid` 中追加卡片，不需要再改导航或设置页。
 */
import { useEffect, useState } from 'react';

import { api, ApiError } from '../api/client';
import type { MavenSettingsInfo } from '../api/client';
import { Field, Notice, PageHeader, Panel } from '../components/ui';
import { useAutoDismiss } from '../lib/useAutoDismiss';

export default function Tools(): JSX.Element {
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [settings, setSettings] = useState<Record<string, string>>({});
  const [mvnPath, setMvnPath] = useState('');
  const [javaHome, setJavaHome] = useState('');
  const [npmPath, setNpmPath] = useState('');
  const [pythonPath, setPythonPath] = useState('');
  const [mavenInfo, setMavenInfo] = useState<MavenSettingsInfo>({ configured: false });
  const [uploading, setUploading] = useState(false);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');

  useAutoDismiss(message, setMessage);

  useEffect(() => {
    Promise.all([api.settings(), api.mavenSettings()])
      .then(([s, m]) => {
        setSettings(s);
        setMvnPath(s.mvn_path ?? '');
        setJavaHome(s.java_home ?? '');
        setNpmPath(s.npm_path ?? '');
        setPythonPath(s.python_path ?? '');
        setMavenInfo(m);
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : '读取工具配置失败'))
      .finally(() => setLoading(false));
  }, []);

  const save = async () => {
    setMessage('');
    setError('');
    setSaving(true);
    try {
      await api.putSettings({
        ...settings,
        mvn_path: mvnPath.trim(),
        java_home: javaHome.trim(),
        npm_path: npmPath.trim(),
        python_path: pythonPath.trim(),
      });
      setMessage('工具配置已保存');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '保存工具配置失败');
    } finally {
      setSaving(false);
    }
  };

  const uploadSettingsXml = async (file: File | undefined) => {
    if (!file) {
      return;
    }
    setMessage('');
    setError('');
    setUploading(true);
    try {
      const xml = await file.text();
      await api.saveMavenSettings(xml);
      setMavenInfo(await api.mavenSettings());
      setMessage('settings.xml 已上传');
    } catch (e) {
      setError(e instanceof ApiError ? e.message : '上传 settings.xml 失败');
    } finally {
      setUploading(false);
    }
  };

  return (
    <>
      <PageHeader
        title="工具配置"
        description="集中配置 Maven、Npm、Python 等工具在 master 上的录制与执行环境。"
        actions={
          <button className="btn" onClick={save} disabled={loading || saving}>
            {saving ? '保存中…' : '保存配置'}
          </button>
        }
      />

      {message ? <Notice tone="ok">{message}</Notice> : null}
      {error ? <Notice tone="danger">{error}</Notice> : null}

      <div className="tools-grid">
        <Panel title="Maven 录制环境" subtitle="master 执行 mvn dependency:go-offline 时使用">
          <div className="form-grid">
            <Field label="mvn 路径" hint="绝对路径或 PATH 中的命令，如 /usr/bin/mvn">
              <input
                value={mvnPath}
                placeholder="mvn"
                onChange={(e) => setMvnPath(e.target.value)}
              />
            </Field>
            <Field label="JAVA_HOME" hint="留空则继承 master 进程环境">
              <input
                value={javaHome}
                placeholder="/usr/lib/jvm/java-17-openjdk"
                onChange={(e) => setJavaHome(e.target.value)}
              />
            </Field>
          </div>

          <Field
            label="settings.xml"
            hint="上传到 master 数据目录；录制时临时清空 mirrors，保留 servers/proxies"
          >
            <div className="row row--tight">
              <label className={`btn btn--secondary btn--sm${uploading ? ' is-disabled' : ''}`}>
                {uploading ? '上传中…' : '选择 settings.xml'}
                <input
                  type="file"
                  accept=".xml"
                  hidden
                  disabled={uploading}
                  onChange={(e) => void uploadSettingsXml(e.target.files?.[0])}
                />
              </label>
              <span className={`badge badge--${mavenInfo.configured ? 'ok' : 'neutral'}`}>
                {mavenInfo.configured ? '已配置' : '未配置'}
              </span>
              {mavenInfo.configured && mavenInfo.size ? (
                <span className="field__hint">{mavenInfo.size} B</span>
              ) : null}
            </div>
          </Field>

          <p className="field__hint">保存后，新建 Maven 录制任务会读取最新的 mvn / JAVA_HOME。</p>
        </Panel>

        <Panel title="Npm 录制环境" subtitle="master 解析 package.json / package-lock.json 时使用">
          <Field label="npm 路径" hint="绝对路径或 PATH 中的命令，如 /usr/bin/npm">
            <input
              value={npmPath}
              placeholder="npm"
              onChange={(e) => setNpmPath(e.target.value)}
            />
          </Field>
          <p className="field__hint">录制 package-lock.json 时不需要执行 npm；录制 package.json 时会调用 npm 生成 lock。</p>
        </Panel>

        <Panel title="Python 录制环境" subtitle="master 执行 pip --dry-run --report 时使用">
          <Field label="python 路径" hint="需要已安装 pip；可填虚拟环境内的 python">
            <input
              value={pythonPath}
              placeholder="python3"
              onChange={(e) => setPythonPath(e.target.value)}
            />
          </Field>
          <p className="field__hint">录制会先解析 requirements.txt 的下载地址，再逐个请求，不安装到 master。</p>
        </Panel>

        <Panel title="Docker 录制环境" subtitle="直接用 Registry v2 API，不依赖 docker daemon">
          <p className="field__hint">录制 manifest、config 和全部 layer；私有仓库支持 Bearer token，不支持需要 docker login 的交互式认证。</p>
        </Panel>
      </div>
    </>
  );
}
