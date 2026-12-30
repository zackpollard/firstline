package firstline.app

import firstline.app.contract.LinkProblem
import java.io.File
import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Test

/** The words are in a file of examples in apps/contract. */
class WordsTest {
    @Test
    fun `the app says it in the words of the contract`() {
        val shared = Json.decodeFromString<Map<String, String>>(File(System.getProperty("contract"), "words.json").readText())
        val said = with(Words) {
            mapOf(
                "needsYou" to NEEDS_YOU, "openToSee" to OPEN_TO_SEE, "unreadable" to UNREADABLE, "acknowledge" to ACKNOWLEDGE, "open" to OPEN,
                "tryAgain" to TRY_AGAIN, "acknowledging" to ACKNOWLEDGING, "notYet" to NOT_YET, "notAcknowledged" to NOT_ACKNOWLEDGED,
                "goesOnPaging" to GOES_ON_PAGING, "acknowledged" to acknowledged(null), "acknowledgedBy" to acknowledged("{name}"),
                "unpairedTitle" to UNPAIRED_TITLE, "unpaired" to unpaired("{server}"), "noAnswer" to NO_ANSWER, "switchedOff" to switchedOff("{server}"),
                "notFromFirstline" to LinkProblem.NotFirstline.says, "incomplete" to LinkProblem.Incomplete.says, "notHttps" to LinkProblem.NotHttps.says,
                "welcomeTitle" to WELCOME_TITLE, "welcome" to WELCOME, "step1" to howToPair[0], "step2" to howToPair[1], "step3" to howToPair[2],
                "scan" to SCAN, "cameraRefused" to CAMERA_REFUSED, "noCamera" to NO_CAMERA, "type" to TYPE, "typeHint" to TYPE_HINT,
                "address" to ADDRESS, "code" to CODE, "next" to NEXT, "cancel" to CANCEL, "done" to DONE, "pairQuestion" to pairQuestion("{server}"),
                "pairWarning" to PAIR_WARNING, "pairedAlready" to pairedAlready(""), "pairedAlreadyFor" to pairedAlready("{name}"),
                "phoneName" to PHONE_NAME, "phoneNameHint" to PHONE_NAME_HINT, "getPages" to GET_PAGES, "needsNotifications" to NEEDS_NOTIFICATIONS,
                "openSettings" to OPEN_SETTINGS, "pairing" to PAIRING, "newCode" to NEW_CODE,
                "sendTest" to SEND_TEST, "lockNow" to LOCK_NOW, "waitingForTest" to WAITING_FOR_TEST, "works" to WORKS, "wasItLoud" to WAS_IT_LOUD,
                "yes" to YES, "no" to NO, "nothingArrived" to NOTHING_ARRIVED, "nothingArrivedMeaning" to nothingArrived(),
                "pages" to PAGES, "noPages" to NO_PAGES, "noPagesMeaning" to NO_PAGES_MEANING, "arrivedLater" to arrived("{length}", "{time}"),
                "thisPhone" to THIS_PHONE, "getsPagesOf" to pagesOf("{name}"), "called" to called("{name}"), "urgentOnly" to URGENT_ONLY,
                "mayNotArrive" to MAY_NOT_ARRIVE, "silent" to silent("{time}"), "openConsole" to OPEN_CONSOLE, "pairAnother" to PAIR_ANOTHER,
                "unpair" to UNPAIR, "unpairQuestion" to unpairQuestion("{server}"), "unpairMeaning" to UNPAIR_MEANING, "forget" to FORGET,
                "forgetMeaning" to forgetMeaning("{server}"),
                "night" to NIGHT, "nothingInTheWay" to NOTHING_IN_THE_WAY, "oneInTheWay" to inTheWay(1),
                "someInTheWay" to inTheWay(2).replace("2", "{number}"), "off" to OFF, "offMeaning" to OFF_MEANING, "leaveIt" to LEAVE_IT,
                "tryIt" to TRY_IT, "tryItMeaning" to TRY_IT_MEANING, "deepSleep" to DEEP_SLEEP,
            )
        }
        assertEquals(shared.toSortedMap(), said.mapValues { it.value.replace("**", "") }.toSortedMap())
    }
}
