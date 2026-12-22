// Package messages has Arabic and English text for the codes of an
// eta.FieldError: the codes of this module's packages and ITIDA's signature
// validation codes. The texts do not name the field; show FieldError.Field
// with them where it helps.
package messages

import "github.com/i-ebraheem/go-eta"

type text struct{ ar, en string }

// Arabic is the Arabic text of e: ETA's own when it sent one, else the text of
// its code, else e.Message.
func Arabic(e eta.FieldError) string {
	if e.MessageAr != "" {
		return e.MessageAr
	}
	if t, ok := lookup(e); ok {
		return t.ar
	}
	return e.Message
}

// English is the English text of e's code, else e.Message.
func English(e eta.FieldError) string {
	if t, ok := lookup(e); ok {
		return t.en
	}
	return e.Message
}

// lookup finds the text of a code. "duplicate" has two meanings: a repeated
// entry of a document names its field, the queue's repeated submission does
// not.
func lookup(e eta.FieldError) (text, bool) {
	if e.Code == "duplicate" && e.Field == "" {
		return duplicateSubmission, true
	}
	if t, ok := own(e.Code); ok {
		return t, true
	}
	return signature(e.Code)
}

var duplicateSubmission = text{
	"سبق أن استلمت مصلحة الضرائب هذا الإرسال. ستُعاد المحاولة لاحقًا، ولا حاجة إلى إصدار المستند من جديد.",
	"ETA has already received this submission. It will be tried again later; do not issue the document again.",
}

// own has the codes of this module. They are written out, so that this package
// does not link the packages that declare them.
func own(code string) (text, bool) {
	switch code {
	case "required":
		return text{"بيان مطلوب لم يُدخل. أكمل البيان ثم أعد المحاولة.",
			"A required value is missing. Fill it in and try again."}, true
	case "invalid":
		return text{"القيمة المدخلة غير صحيحة. راجعها وصحّحها.",
			"The value is not valid. Check and correct it."}, true
	case "not_positive":
		return text{"يجب أن تكون القيمة أكبر من صفر.", "The value must be greater than zero."}, true
	case "negative":
		return text{"لا يجوز أن تكون القيمة سالبة.", "The value must not be negative."}, true
	case "out_of_range":
		return text{"القيمة خارج الحدود المسموح بها (رقم أكبر أو أصغر من اللازم، أو نص أطول من المسموح). صحّحها.",
			"The value is outside the allowed limits (a number too large or small, or a text too long). Correct it."}, true
	case "overflow":
		return text{"الرقم أكبر مما يمكن حسابه. راجع الكميات والأسعار.",
			"The number is too large to compute. Check the quantities and prices."}, true
	case "unsupported":
		return text{"هذه الحالة غير مدعومة في البرنامج. غيّر طريقة إدخالها أو راجع مورّد البرنامج.",
			"This case is not supported. Enter it another way or ask your software supplier."}, true
	case "not_allowed":
		return text{"هذا البيان غير مسموح به في هذه الحالة. احذفه.",
			"This value is not allowed here. Remove it."}, true
	case "duplicate":
		return text{"هذا البيان مكرر. احذف التكرار.", "This entry is repeated. Remove the repetition."}, true
	case "booked_mismatch":
		return text{"المبلغ المسجل في حساباتك لا يطابق المبلغ المحسوب. راجع السعر والكمية والخصم والضريبة.",
			"The amount booked in your accounts differs from the computed one. Check price, quantity, discount and tax."}, true
	case "same_as_issuer", "same_as_seller":
		return text{"لا يمكن أن يكون المشتري هو البائع نفسه. صحّح رقم تسجيل المشتري.",
			"The buyer cannot be the seller. Correct the buyer's registration number."}, true
	case "buyer_required":
		return text{"قيمة هذا البيع تستلزم تسجيل بيانات المشتري. أدخل اسمه ورقمه القومي، أو لا تُتمّ البيع.",
			"This total needs an identified buyer. Enter the name and national ID, or do not complete the sale."}, true
	case "check_digit":
		return text{"رقم التحقق في الكود العالمي (GS1) غير صحيح. راجع رقم الباركود.",
			"The check digit of the GS1 code is wrong. Check the barcode number."}, true
	case "too_large":
		return text{"المستند أكبر من الحد المسموح بإرساله. قسّمه إلى أكثر من مستند.",
			"The document is larger than can be sent. Split it into several."}, true
	case "refused":
		return text{"رفضت مصلحة الضرائب استلام المستند. راجع بياناته، وإن تكرر الرفض فراجع مورّد البرنامج.",
			"ETA refused to take the document. Check it; if this repeats, ask your software supplier."}, true
	case "rejected":
		return text{"رفضت مصلحة الضرائب المستند دون ذكر السبب. راجع بياناته أو راجع مورّد البرنامج.",
			"ETA refused the document without a reason. Check it or ask your software supplier."}, true
	case "auth":
		return text{"رفضت مصلحة الضرائب بيانات الدخول. راجع معرّف العميل والرقم السري في الإعدادات وصلاحية التسجيل لدى المصلحة.",
			"ETA refused the sign-in. Check the client ID and secret in the settings and your registration with ETA."}, true
	case "rate_limited":
		return text{"منظومة الضرائب مشغولة أو بلغ عدد الطلبات حده. ستُعاد المحاولة تلقائيًا بعد قليل.",
			"ETA is busy or the request limit was reached. It will be tried again shortly."}, true
	case "unavailable":
		return text{"تعذّر الاتصال بمنظومة الضرائب. تأكد من الإنترنت، وستُعاد المحاولة تلقائيًا.",
			"ETA could not be reached. Check the internet connection; it will be tried again."}, true
	case "missing":
		return text{"لم يتضمن رد مصلحة الضرائب هذا المستند. ستُعاد المحاولة تلقائيًا.",
			"ETA's answer did not mention the document. It will be tried again."}, true
	case "lookup_failed":
		return text{"تعذّر التأكد من وصول المستند إلى مصلحة الضرائب. ستُعاد المحاولة تلقائيًا.",
			"Could not check whether ETA has the document. It will be tried again."}, true
	case "status_failed":
		return text{"تعذّر معرفة حالة المستند لدى مصلحة الضرائب. ستُعاد المحاولة تلقائيًا.",
			"Could not get the document's status from ETA. It will be tried again."}, true
	case "prepare_failed":
		return text{"تعذّر تجهيز المستند للإرسال. ستُعاد المحاولة، وإن استمرت المشكلة فراجع مورّد البرنامج.",
			"The document could not be prepared for sending. It will be tried again; if this persists, ask your software supplier."}, true
	case "held":
		return text{"الإرسال متوقف بسبب مشكلة تخص كل المستندات، مثل التوقيع الإلكتروني. تأكد من توصيل وحدة التوقيع وصلاحية الشهادة والرقم السري.",
			"Sending is on hold because of a problem that affects every document, such as the signature. Check the signing token, the certificate's validity and the PIN."}, true
	case "bad_body":
		return text{"بيانات المستند المحفوظة تالفة ولا يمكن إرسالها. أصدر المستند من جديد أو راجع مورّد البرنامج.",
			"The stored document is damaged and cannot be sent. Issue it again or ask your software supplier."}, true
	case "duplicate_internal_id":
		return text{"يوجد مستندان بالرقم الداخلي نفسه. استخدم رقمًا مختلفًا لكل مستند.",
			"Two documents have the same internal number. Give each its own."}, true
	case "duplicate_uuid":
		return text{"يوجد إيصالان بالمعرّف الفريد نفسه. تأكد من أن البيع نفسه لم يُسجّل مرتين.",
			"Two receipts have the same unique identifier. Check that one sale was not recorded twice."}, true
	case "reasons_unavailable":
		return text{"رأت مصلحة الضرائب أن الإيصال غير صالح ولم تذكر السبب. راجع الإيصال على بوابة المصلحة.",
			"ETA marks the receipt invalid without saying why. Look it up in ETA's portal."}, true
	case "no_tax_rule":
		return text{"لا توجد قاعدة ضريبية لهذا الصنف في هذا التاريخ. حدّد الضريبة في الإعدادات أو راجع محاسبك.",
			"There is no tax rule for this item on this date. Set the tax in the settings or ask your accountant."}, true
	case "overlapping_rules":
		return text{"توجد قاعدتان ضريبيتان للصنف نفسه في الفترة نفسها. صحّح تواريخ القواعد.",
			"Two tax rules cover the same class at the same time. Correct their dates."}, true
	}
	return text{}, false
}
