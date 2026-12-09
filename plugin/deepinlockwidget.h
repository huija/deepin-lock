// SPDX-License-Identifier: GPL-3.0-or-later
//
// Lock-screen widget for deepin-lock. It asks the running app whether the
// paired phone is present and the lock belongs to the app; on "yes" it
// reports a successful custom-auth factor, and dde-session-shell unlocks the
// session itself.

#ifndef DEEPINLOCKWIDGET_H
#define DEEPINLOCKWIDGET_H

#include <QString>
#include <QWidget>

class QDBusInterface;
class QLabel;
class QPushButton;
class QTimer;

class DeepinLockWidget : public QWidget
{
    Q_OBJECT

public:
    explicit DeepinLockWidget(QWidget *parent = nullptr);

    void reset();
    void refreshStatus();
    void focusButton();

Q_SIGNALS:
    void unlockAllowed();

protected:
    void showEvent(QShowEvent *event) override;
    void hideEvent(QHideEvent *event) override;
    void changeEvent(QEvent *event) override;

private:
    void requestUnlock();
    void setStatus(const QString &text, bool enableButton);
    void initUI();
    void applyStyle();

    QPushButton *m_button = nullptr;
    QLabel *m_status = nullptr;
    QDBusInterface *m_statusIface = nullptr;
    QDBusInterface *m_unlockIface = nullptr;
    QTimer *m_refresh = nullptr;
    // The accent the stylesheet's focus border was built with, so a palette
    // change reapplies it only when the color actually changed.
    QString m_accent;
    bool m_busy = false;
    // Set when the widget appears: the first status reply then moves the
    // keyboard focus to the button, which may still be disabled while the
    // query is in flight.
    bool m_focusPending = false;
};

#endif // DEEPINLOCKWIDGET_H
