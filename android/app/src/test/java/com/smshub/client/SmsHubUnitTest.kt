package com.smshub.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SmsHubUnitTest {
    @Test
    fun buildHttpApiUrlHandlesSchemesAndPaths() {
        assertEquals("https://sms.lgkit.cn/api/device/sms", SmsParser.buildHttpApiUrl("https://sms.lgkit.cn/", "/api/device/sms"))
        assertEquals("http://127.0.0.1:8787/api/device/ping", SmsParser.buildHttpApiUrl("http://127.0.0.1:8787", "/api/device/ping"))
        assertEquals("https://sms.lgkit.cn/api/device/sms", SmsParser.buildHttpApiUrl("sms.lgkit.cn", "api/device/sms"))
        assertNull(SmsParser.buildHttpApiUrl("   ", "/api/device/sms"))
    }

    @Test
    fun parsePairingQrHandlesJsonAndUriFormats() {
        assertEquals(
            "https://sms.lgkit.cn" to "dev_abc123",
            SmsParser.parsePairingQr("""{"server":"https://sms.lgkit.cn/","token":"dev_abc123"}""")
        )
        assertEquals(
            "http://192.168.1.10:8787" to "dev_xyz",
            SmsParser.parsePairingQr("smshub://pair?server=http%3A%2F%2F192.168.1.10%3A8787%2F&token=dev_xyz")
        )
        assertNull(SmsParser.parsePairingQr("""{"server":"https://sms.lgkit.cn"}"""))
        assertNull(SmsParser.parsePairingQr("not-a-valid-qr"))
        assertNull(SmsParser.parsePairingQr("   "))
    }

    @Test
    fun sha256HexIsDeterministic() {
        val h1 = SmsParser.sha256Hex("sync|1|1|10086|1796605600000|hello")
        val h2 = SmsParser.sha256Hex("sync|1|1|10086|1796605600000|hello")
        assertEquals(64, h1.length)
        assertEquals(h1, h2)
    }
}
