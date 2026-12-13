import { Link } from 'react-router-dom'
import { useAuth } from '../auth'
import { useI18n } from '../i18n'
import { useTailscaleUpdate } from '../useTailscaleUpdate'

// TailscaleVersion shows the installed Tailscale version and links to Settings
// when a newer one is known.
export default function TailscaleVersion() {
  const { t } = useI18n()
  const { accessToken, logout } = useAuth()
  const { update } = useTailscaleUpdate(accessToken, logout)
  if (!update) return null
  return <p className="tailscale-version">
    {t('Tailscale {version}', { version: update.currentVersion })}
    {update.state === 'UPDATING' ? <> · {t('Updating…')}</> : update.updateAvailable && <> · <Link
      className={update.urgentSecurityUpdate ? 'tailscale-version__urgent' : undefined} to="/settings">
      {t(update.urgentSecurityUpdate ? 'Security update available' : 'Update available')}</Link></>}
  </p>
}
