package com.smshub.client

import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper

data class PendingEnvelope(
    val msgId: String,
    val envelopeJson: String,
    val createdAt: Long,
)

class OfflineQueueDb private constructor(context: Context) :
    SQLiteOpenHelper(context.applicationContext, "sms_hub_queue.db", null, 1) {

    override fun onCreate(db: SQLiteDatabase) {
        db.execSQL(
            """
            CREATE TABLE IF NOT EXISTS pending_sms (
                id TEXT PRIMARY KEY,
                envelope_json TEXT NOT NULL,
                created_at INTEGER NOT NULL
            )
            """.trimIndent()
        )
        db.execSQL("CREATE INDEX IF NOT EXISTS idx_pending_sms_created ON pending_sms(created_at ASC)")
    }

    override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
        // Initial V1 schema
    }

    @Synchronized
    fun enqueue(msgId: String, envelopeJson: String, createdAt: Long = System.currentTimeMillis()) {
        val cv = ContentValues().apply {
            put("id", msgId)
            put("envelope_json", envelopeJson)
            put("created_at", createdAt)
        }
        val db = writableDatabase
        db.insertWithOnConflict("pending_sms", null, cv, SQLiteDatabase.CONFLICT_IGNORE)
        db.execSQL(
            "DELETE FROM pending_sms WHERE id NOT IN (SELECT id FROM pending_sms ORDER BY created_at DESC LIMIT ?)",
            arrayOf(MAX_QUEUE_SIZE.toString())
        )
    }

    @Synchronized
    fun peekBatch(limit: Int = 50): List<PendingEnvelope> {
        val out = mutableListOf<PendingEnvelope>()
        readableDatabase.rawQuery(
            "SELECT id, envelope_json, created_at FROM pending_sms ORDER BY created_at ASC LIMIT ?",
            arrayOf(limit.toString())
        ).use { cursor ->
            while (cursor.moveToNext()) {
                out.add(
                    PendingEnvelope(
                        msgId = cursor.getString(0),
                        envelopeJson = cursor.getString(1),
                        createdAt = cursor.getLong(2),
                    )
                )
            }
        }
        return out
    }

    @Synchronized
    fun removeById(msgId: String): Boolean {
        val deleted = writableDatabase.delete("pending_sms", "id = ?", arrayOf(msgId))
        return deleted > 0
    }

    @Synchronized
    fun count(): Int {
        readableDatabase.rawQuery("SELECT COUNT(*) FROM pending_sms", null).use { cursor ->
            return if (cursor.moveToFirst()) cursor.getInt(0) else 0
        }
    }

    companion object {
        private const val MAX_QUEUE_SIZE = 200

        @Volatile
        private var instance: OfflineQueueDb? = null

        fun getInstance(context: Context): OfflineQueueDb {
            return instance ?: synchronized(this) {
                instance ?: OfflineQueueDb(context).also { instance = it }
            }
        }
    }
}
