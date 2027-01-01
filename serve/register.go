package serve

import "sync"

var registerOnce sync.Once

// register 集中注册所有 HTTP/WS 路由。
// 必须在 loadConfig 之后调用，因为部分路由（如 upload）依赖 workDir。
// 用 sync.Once 保证幂等：测试代码会反复调用 register()。
func register() {
	registerOnce.Do(func() {
		registerChat()
		registerConfigKeys()
		registerChatPrompt()
		registerChatParams()
		registerFiles()
		registerGwConn()
		registerGwRegister()
		registerInit()
		registerConfigCopy()
		registerLogin()
		registerLogout()
		registerModels()
		registerNotifications()
		registerNotifyWS()
		registerPaths()
		registerProbe()
		registerPrefs()
		registerSkills()
		registerExport()
		registerImport()
		registerSkillFiles()
		registerSessions()
		registerArchive()
		registerEscape()
		registerScheduledTasks()
		registerChatroomRoles()
		registerScheduleExecs()
		registerSessionParams()
		registerStatus()
		registerHealth()
		registerRecommend()
		registerTasks()
		registerTokenUsage()
		registerUpdates()
		registerUser()
		registerVendors()
		registerVersion()
		registerWhoAmI()

		registerUploadsDelete()
		registerUploadRoute()
	})
	startSearchMaintenance()
}
