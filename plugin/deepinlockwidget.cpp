// SPDX-License-Identifier: GPL-3.0-or-later

#include "deepinlockwidget.h"

#include <QCoreApplication>
#include <QDBusConnection>
#include <QDBusError>
#include <QDBusInterface>
#include <QDBusPendingCallWatcher>
#include <QDBusPendingReply>
#include <QEvent>
#include <QHideEvent>
#include <QJsonDocument>
#include <QJsonObject>
#include <QLabel>
#include <QPalette>
#include <QPushButton>
#include <QShowEvent>
#include <QTimer>
#include <QVBoxLayout>

namespace {
constexpr auto ServiceName = "io.github.deepinlock.Control";
constexpr auto ObjectPath = "/io/github/deepinlock/Control";
constexpr auto Interface = "io.github.deepinlock.Control";

QString trStatus(const char *text)
{
    return QCoreApplication::translate("DeepinLockWidget", text);
}
} // namespace

DeepinLockWidget::DeepinLockWidget(QWidget *parent)
    : QWidget(parent)
{
    setObjectName(QStringLiteral("DeepinLockWidget"));
    initUI();
    refreshStatus();
}

void DeepinLockWidget::initUI()
{
    m_statusIface = new QDBusInterface(QString::fromLatin1(ServiceName),
                                       QString::fromLatin1(ObjectPath),
                                       QString::fromLatin1(Interface),
                                       QDBusConnection::sessionBus(),
                                       this);
    m_statusIface->setTimeout(2000);

    // An unlock may page the phone and wait for the Bluetooth link.
    m_unlockIface = new QDBusInterface(QString::fromLatin1(ServiceName),
                                       QString::fromLatin1(ObjectPath),
                                       QString::fromLatin1(Interface),
                                       QDBusConnection::sessionBus(),
                                       this);
    m_unlockIface->setTimeout(9000);

    m_button = new QPushButton(this);
    m_button->setObjectName(QStringLiteral("deepinLockButton"));
    m_button->setText(trStatus("手机解锁"));
    m_button->setMinimumSize(280, 40);
    m_button->setDefault(true);
    m_button->setAutoDefault(true);
    m_button->setFocusPolicy(Qt::StrongFocus);
    // Chameleon draws its own focus rect inside the button's content box,
    // which leaves a wide gap to the border. The stylesheet draws one on
    // the border instead.
    m_button->setProperty("_d_dtk_noFocusRect", true);

    m_status = new QLabel(this);
    m_status->setObjectName(QStringLiteral("deepinLockStatus"));
    m_status->setAlignment(Qt::AlignHCenter);
    m_status->setWordWrap(true);
    // Reserve the line even while it is empty, so the button does not move
    // when the status appears or goes.
    m_status->setMinimumHeight(18);

    // While the lock screen is up the phone can connect or disconnect; the
    // status line follows that instead of freezing at the first answer.
    m_refresh = new QTimer(this);
    m_refresh->setInterval(3000);
    connect(m_refresh, &QTimer::timeout, this, &DeepinLockWidget::refreshStatus);

    auto *layout = new QVBoxLayout(this);
    layout->setContentsMargins(0, 0, 0, 0);
    layout->setSpacing(8);
    layout->addWidget(m_button, 0, Qt::AlignHCenter);
    layout->addWidget(m_status, 0, Qt::AlignHCenter);

    setFocusProxy(m_button);
    applyStyle();

    connect(m_button, &QPushButton::clicked, this, &DeepinLockWidget::requestUnlock);
}

void DeepinLockWidget::applyStyle()
{
    const QString accent = palette().color(QPalette::Highlight).name();
    if (accent == m_accent && !styleSheet().isEmpty()) {
        return;
    }
    m_accent = accent;
    setStyleSheet(QStringLiteral(
        "QPushButton#deepinLockButton {"
        "  color: #ffffff;"
        "  background: rgba(255, 255, 255, 14%);"
        "  border: 1px solid rgba(255, 255, 255, 28%);"
        "  border-radius: 10px;"
        "  padding: 10px 28px;"
        "  font-size: 15px;"
        "  font-weight: 500;"
        "}"
        "QPushButton#deepinLockButton:hover {"
        "  background: rgba(255, 255, 255, 22%);"
        "}"
        "QPushButton#deepinLockButton:pressed {"
        "  background: rgba(255, 255, 255, 32%);"
        "}"
        "QPushButton#deepinLockButton:disabled {"
        "  color: rgba(255, 255, 255, 45%);"
        "  border-color: rgba(255, 255, 255, 12%);"
        "}"
        "QPushButton#deepinLockButton:focus {"
        // Two pixels, on the border itself. The padding gives back the
        // pixel the wider border takes, so the label does not move.
        "  border: 2px solid %1;"
        "  padding: 9px 27px;"
        "}"
        "QLabel#deepinLockStatus {"
        "  color: rgba(255, 255, 255, 72%);"
        "  font-size: 12px;"
        "}").arg(accent));
}

void DeepinLockWidget::changeEvent(QEvent *event)
{
    if (event->type() == QEvent::PaletteChange
            || event->type() == QEvent::ApplicationPaletteChange) {
        applyStyle();
    }
    QWidget::changeEvent(event);
}

void DeepinLockWidget::showEvent(QShowEvent *event)
{
    QWidget::showEvent(event);
    m_focusPending = true;
    if (m_refresh) {
        m_refresh->start();
    }
    refreshStatus();
}

void DeepinLockWidget::hideEvent(QHideEvent *event)
{
    if (m_refresh) {
        m_refresh->stop();
    }
    QWidget::hideEvent(event);
}

void DeepinLockWidget::focusButton()
{
    if (m_button && m_button->isEnabled()) {
        m_button->setFocus(Qt::OtherFocusReason);
    }
}

void DeepinLockWidget::reset()
{
    m_busy = false;
    m_focusPending = true;
    refreshStatus();
}

void DeepinLockWidget::setStatus(const QString &text, bool enableButton)
{
    if (m_status) {
        m_status->setText(text);
    }
    if (m_button) {
        m_button->setEnabled(!m_busy && enableButton);
    }
}

void DeepinLockWidget::refreshStatus()
{
    if (m_busy || !m_statusIface) {
        return;
    }
    auto *watcher = new QDBusPendingCallWatcher(m_statusIface->asyncCall(QStringLiteral("Status")), this);
    connect(watcher, &QDBusPendingCallWatcher::finished, this, [this](QDBusPendingCallWatcher *w) {
        w->deleteLater();

        QDBusPendingReply<QString> reply = *w;
        if (reply.isError()) {
            const QDBusError err = reply.error();
            if (err.type() == QDBusError::ServiceUnknown
                    || err.name() == QStringLiteral("org.freedesktop.DBus.Error.NameHasNoOwner")) {
                setStatus(trStatus("deepin-lock 未运行"), false);
            } else if (err.type() == QDBusError::TimedOut || err.type() == QDBusError::NoReply) {
                setStatus(trStatus("deepin-lock 没有响应"), true);
            } else {
                setStatus(trStatus("无法读取 deepin-lock 状态"), true);
            }
            return;
        }

        const QJsonObject obj = QJsonDocument::fromJson(reply.value().toUtf8()).object();
        if (!obj.value(QStringLiteral("running")).toBool()) {
            setStatus(trStatus("deepin-lock 未运行"), false);
            return;
        }
        if (!obj.value(QStringLiteral("locked")).toBool()) {
            // The lock screen can be visible a moment before it reports
            // itself locked (and it is going away after an unlock). Saying
            // "not locked" on a lock screen only confuses.
            setStatus(QString(), true);
            return;
        }
        if (!obj.value(QStringLiteral("present")).toBool()) {
            // The button knowingly pages the phone, so do not tell the user
            // to give up: they may have just switched its Bluetooth on.
            setStatus(trStatus("手机不在场，点击会先尝试连接"), true);
        } else {
            setStatus(trStatus("手机在场，按回车或点击按钮解锁"), true);
        }

        if (m_focusPending && m_button && m_button->isEnabled()) {
            m_focusPending = false;
            focusButton();
        }
    });
}

void DeepinLockWidget::requestUnlock()
{
    if (m_busy || !m_unlockIface) {
        return;
    }
    m_busy = true;
    setStatus(trStatus("正在连接手机…"), false);

    auto *watcher = new QDBusPendingCallWatcher(m_unlockIface->asyncCall(QStringLiteral("Unlock")), this);
    connect(watcher, &QDBusPendingCallWatcher::finished, this, [this](QDBusPendingCallWatcher *w) {
        w->deleteLater();

        QDBusPendingReply<int> reply = *w;
        if (reply.isError()) {
            m_busy = false;
            const QDBusError err = reply.error();
            if (err.type() == QDBusError::ServiceUnknown
                    || err.name() == QStringLiteral("org.freedesktop.DBus.Error.NameHasNoOwner")) {
                setStatus(trStatus("deepin-lock 未运行"), false);
            } else {
                setStatus(trStatus("连接手机超时，请重试或改用密码"), true);
            }
            return;
        }

        const int code = reply.value();
        if (code == 0) {
            // dde-session-shell takes over from here: the callback turns
            // this into a successful custom-auth factor.
            setStatus(trStatus("正在解锁…"), false);
            Q_EMIT unlockAllowed();
            // If the lock screen does not complete for some reason, let the
            // user try again instead of leaving the button dead.
            QTimer::singleShot(3000, this, [this] {
                m_busy = false;
                refreshStatus();
            });
            return;
        }

        m_busy = false;
        switch (code) {
        case 2:
            setStatus(trStatus("手机不在场，连接失败后请用密码"), true);
            break;
        case 3:
            // On the lock screen this usually means the app has not read
            // the lock state yet, not that the screen is open.
            setStatus(trStatus("锁屏状态读取中，请重试"), true);
            break;
        default:
            setStatus(trStatus("当前无法解锁，请用密码"), true);
            break;
        }
    });
}
