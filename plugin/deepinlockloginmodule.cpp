// SPDX-License-Identifier: GPL-3.0-or-later

#include "deepinlockloginmodule.h"
#include "deepinlockwidget.h"

#include <QCoreApplication>
#include <QDBusConnection>
#include <QDBusInterface>
#include <QDBusReply>
#include <QJsonDocument>
#include <QJsonObject>

namespace {
constexpr auto ServiceName = "io.github.deepinlock.Control";
constexpr auto ObjectPath = "/io/github/deepinlock/Control";
constexpr auto Interface = "io.github.deepinlock.Control";

// phoneUnlockReady asks the running app whether the credential device is
// present. A missing app or a slow answer counts as "not ready", so the
// lock screen keeps the user's usual auth type instead of selecting a phone
// that cannot unlock.
bool phoneUnlockReady()
{
    QDBusInterface iface(QString::fromLatin1(ServiceName),
                         QString::fromLatin1(ObjectPath),
                         QString::fromLatin1(Interface),
                         QDBusConnection::sessionBus());
    iface.setTimeout(300);
    const QDBusReply<QString> reply = iface.call(QStringLiteral("Status"));
    if (!reply.isValid()) {
        return false;
    }
    const QJsonObject obj = QJsonDocument::fromJson(reply.value().toUtf8()).object();
    return obj.value(QStringLiteral("running")).toBool()
            && obj.value(QStringLiteral("present")).toBool();
}
} // namespace

namespace dss {
namespace module_v2 {

DeepinLockLoginModule::DeepinLockLoginModule(QObject *parent)
    : QObject(parent)
{
    setObjectName(QStringLiteral("deepin-lock"));
}

DeepinLockLoginModule::~DeepinLockLoginModule()
{
    delete m_widget;
    m_widget = nullptr;
}

void DeepinLockLoginModule::init()
{
    if (m_widget) {
        return;
    }
    m_widget = new DeepinLockWidget();
    connect(m_widget, &DeepinLockWidget::unlockAllowed, this, [this] {
        if (!m_authCallback) {
            return;
        }
        AuthCallbackData data;
        data.result = AuthResult::Success;
        // An empty account means "the current user": the lock screen sends
        // the token to the account it is already showing.
        data.account = QString();
        data.token = QStringLiteral("deepin-lock");
        data.message = QStringLiteral("Bluetooth credential present");
        m_authCallback(&data, m_appData);
    });
}

QString DeepinLockLoginModule::key() const
{
    return objectName();
}

QWidget *DeepinLockLoginModule::content()
{
    return m_widget;
}

QString DeepinLockLoginModule::icon() const
{
    return QStringLiteral("/usr/share/icons/hicolor/256x256/apps/deepin-lock.png");
}

DeepinLockLoginModule::LoadType DeepinLockLoginModule::loadPluginType() const
{
    // dssAppType is 0 on the lock screen and 1 in the greeter. The greeter
    // has no running deepin-lock instance to ask, so keep the button off.
    const QCoreApplication *app = QCoreApplication::instance();
    if (app) {
        const QVariant type = app->property("dssAppType");
        if (type.isValid() && type.toInt() != 0) {
            return dss::module::BaseModuleInterface::Notload;
        }
    }
    return dss::module::BaseModuleInterface::Load;
}

void DeepinLockLoginModule::setAuthCallback(AuthCallbackFun func)
{
    m_authCallback = func;
}

void DeepinLockLoginModule::setMessageCallback(MessageCallbackFunc func)
{
    m_messageCallback = func;
}

void DeepinLockLoginModule::setAppData(AppDataPtr data)
{
    m_appData = data;
}

QString DeepinLockLoginModule::message(const QString &message)
{
    const QJsonObject obj = QJsonDocument::fromJson(message.toUtf8()).object();
    const QString cmd = obj.value(QStringLiteral("CmdType")).toString();

    QJsonObject data;
    if (cmd == QStringLiteral("GetConfigs")) {
        data[QStringLiteral("ShowAvatar")] = true;
        data[QStringLiteral("ShowUserName")] = true;
        data[QStringLiteral("ShowSwitchButton")] = true;
        data[QStringLiteral("ShowLockButton")] = false;
        // Default to the phone only when it can actually unlock now. When
        // it is away (or deepin-lock is not running), fall back to whatever
        // the user used last: a dead "phone unlock" as the selected factor
        // forces an extra click before the password can be typed.
        data[QStringLiteral("DefaultAuthLevel")] = phoneUnlockReady()
                ? static_cast<int>(DefaultAuthLevel::StrongDefault)
                : static_cast<int>(DefaultAuthLevel::NoDefault);
        data[QStringLiteral("DisableOtherAuthentications")] = false;
    } else if (cmd == QStringLiteral("StartAuth")) {
        if (m_widget) {
            m_widget->refreshStatus();
            m_widget->focusButton();
        }
    }

    QJsonObject reply {
        {QStringLiteral("Code"), 0},
        {QStringLiteral("Message"), QStringLiteral("Success")},
        {QStringLiteral("Data"), data}
    };
    return QString::fromUtf8(QJsonDocument(reply).toJson(QJsonDocument::Compact));
}

void DeepinLockLoginModule::reset()
{
    if (m_widget) {
        m_widget->reset();
    }
}

} // namespace module_v2
} // namespace dss
