cmake_minimum_required(VERSION 3.16)
project(dss-deepinlock-plugin LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_AUTOMOC ON)

find_package(Qt6 REQUIRED COMPONENTS Core Gui Widgets DBus)

add_library(dss-deepinlock-plugin SHARED
    deepinlockloginmodule.cpp
    deepinlockwidget.cpp
)

target_include_directories(dss-deepinlock-plugin PRIVATE include)
target_link_libraries(dss-deepinlock-plugin PRIVATE
    Qt6::Core
    Qt6::Gui
    Qt6::Widgets
    Qt6::DBus
)

install(TARGETS dss-deepinlock-plugin
    LIBRARY DESTINATION lib/dde-session-shell/modules
)
