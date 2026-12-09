// SPDX-License-Identifier: GPL-3.0-or-later

#ifndef DEEPINLOCKLOGINMODULE_H
#define DEEPINLOCKLOGINMODULE_H

#include "login_module_interface_v2.h"

#include <QWidget>

class DeepinLockWidget;

namespace dss {
namespace module_v2 {

// DeepinLockLoginModule adds a "phone unlock" factor to the DDE lock screen.
// The actual authentication is done by the running deepin-lock app: it
// answers whether the credential device is present and the lock is its own.
class DeepinLockLoginModule : public QObject, public LoginModuleInterfaceV2
{
    Q_OBJECT
    Q_PLUGIN_METADATA(IID "com.deepin.dde.shell.Modules_v2.Login" FILE "login.json")
    Q_INTERFACES(dss::module_v2::LoginModuleInterfaceV2)

public:
    explicit DeepinLockLoginModule(QObject *parent = nullptr);
    ~DeepinLockLoginModule() override;

    void init() override;
    QString key() const override;
    QWidget *content() override;
    QString icon() const override;
    LoadType loadPluginType() const override;

    void setAuthCallback(AuthCallbackFun func) override;
    void setMessageCallback(MessageCallbackFunc func) override;
    void setAppData(AppDataPtr data) override;
    QString message(const QString &message) override;
    void reset() override;

private:
    AuthCallbackFun m_authCallback = nullptr;
    MessageCallbackFunc m_messageCallback = nullptr;
    AppDataPtr m_appData = nullptr;
    DeepinLockWidget *m_widget = nullptr;
};

} // namespace module_v2
} // namespace dss

#endif // DEEPINLOCKLOGINMODULE_H
